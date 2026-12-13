//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"edgeuninstall/internal/logic"
)

// Application IDs of the Microsoft Edge channels in the registry
// (Microsoft Edge Update policy documentation).
const (
	edgeStableGUID = "{56EB18F8-B008-4CBD-B6D2-8C97FE7E9062}"
	edgeBetaGUID   = "{2CD8A007-E189-409D-A2C8-9AF4EF3C72AA}"
	edgeDevGUID    = "{0D50BFEC-CD6A-4F9A-964C-C7416E3ACB10}"
	edgeCanaryGUID = "{65C35B14-6C1D-4122-AC46-7148CC9D6497}"
)

var edgeChannelGUIDs = []string{edgeStableGUID, edgeBetaGUID, edgeDevGUID, edgeCanaryGUID}

// result collects what was done, for the final summary.
type result struct {
	deleteData  bool
	block       bool
	restore     bool
	official    bool
	forced      bool
	dirsRemoved []string
	dirsFailed  []string
	regRemoved  int
	shortcuts   int
	dataDeleted bool
	blocked     bool
	removeCore  bool
	coreRemoved bool
}

// ---------------------------------------------------------------------------
// Helpers.
// ---------------------------------------------------------------------------

func findRemainingExes() []string {
	var res []string
	for _, r := range edgeRoots() {
		if dirExists(r.Path) {
			res = append(res, findEdgeExes(r.Path)...)
		}
	}
	return res
}

// stableExePresent reports whether the stable browser (msedge.exe) exists.
func stableExePresent() bool {
	for _, p := range findRemainingExes() {
		if strings.EqualFold(filepath.Base(p), "msedge.exe") {
			return true
		}
	}
	return false
}

func waitStableGone(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !stableExePresent() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(2 * time.Second)
	}
}

func showRemaining(exes []string) {
	const maxShow = 6
	for i, p := range exes {
		if i == maxShow {
			info("... и ещё %d файл(ов).", len(exes)-maxShow)
			break
		}
		info("Остался файл: %s", p)
	}
}

// ---------------------------------------------------------------------------
// Steps.
// ---------------------------------------------------------------------------

// createRestorePoint tries to create a system restore point. It returns false
// if the user decides to stop.
func createRestorePoint(res *result) bool {
	step("Создание точки восстановления")
	if opts.NoRestorePoint {
		info("Пропущено (указан параметр -no-restore-point).")
		return true
	}
	ps := filepath.Join(sysRoot(), `System32\WindowsPowerShell\v1.0\powershell.exe`)
	script := `$ErrorActionPreference = 'Stop'; Checkpoint-Computer -Description 'edge-uninstall' -RestorePointType 'MODIFY_SETTINGS'`
	_, err := runCmd(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	if err == nil {
		ok("Точка восстановления создана.")
		res.restore = true
		return true
	}
	warn("Не удалось создать точку восстановления (код: %s).", errText(err))
	info("Обычно это значит, что защита системы отключена:")
	info("Панель управления → Восстановление → Настройка восстановления системы.")
	if opts.Yes {
		return true
	}
	return askYesNo("Продолжить без точки восстановления?", false)
}

func stopProcesses() {
	step("Остановка процессов Edge")
	info("Закрываю браузер и службы обновления Edge...")
	killEdgeProcesses()
	stopEdgeServices()
	ok("Процессы остановлены.")
}

// officialUninstall runs the uninstaller that ships with Edge.
func officialUninstall(e *edgeInfo, res *result) {
	step("Штатное удаление через деинсталлятор Edge")
	if !stableExePresent() {
		ok("Файлы браузера уже отсутствуют.")
		res.official = true
		return
	}

	// The uninstaller refuses to work unless this value is present.
	for _, key := range []string{
		`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdateDev`,
		`HKLM\SOFTWARE\Microsoft\EdgeUpdateDev`,
	} {
		if err := regAddDWORD(key, "AllowUninstall", 1); err != nil {
			warn("Не удалось задать %s\\AllowUninstall: %s", key, errText(err))
		}
	}

	type job struct {
		prog string
		args []string
	}
	var jobs []job
	seen := map[string]bool{}
	for _, k := range e.Uninstall {
		prog, args := logic.SplitCommandLine(k.Values["uninstallstring"])
		if prog == "" || !fileExists(prog) || seen[strings.ToLower(prog)] {
			continue
		}
		seen[strings.ToLower(prog)] = true
		if !logic.HasArg(args, "--force-uninstall") {
			args = append(args, "--force-uninstall")
		}
		jobs = append(jobs, job{prog, args})
	}
	if len(jobs) == 0 && e.Setup != "" {
		jobs = append(jobs, job{e.Setup, []string{"--uninstall", "--system-level", "--verbose-logging", "--force-uninstall"}})
	}
	if len(jobs) == 0 {
		fail("Штатный деинсталлятор Edge не найден.")
		return
	}

	// The uninstaller may finish its work in a background process, so the
	// result is judged by the files, not by the exit code alone. When the
	// exit code already indicates a failure, waiting is cut short.
	allOK := true
	for _, j := range jobs {
		info("Запуск: %s %s", j.prog, strings.Join(j.args, " "))
		code, err := runSetup(j.prog, j.args, 10*time.Minute)
		if err != nil {
			fail("Не удалось запустить деинсталлятор: %s", errText(err))
			allOK = false
			continue
		}
		info("Деинсталлятор завершился с кодом %d.", code)
		if code != 0 {
			allOK = false
		}
	}

	timeout := 90 * time.Second
	if !allOK {
		timeout = 15 * time.Second
	}
	if !waitStableGone(timeout) {
		warn("Штатный деинсталлятор не удалил браузер.")
		return
	}
	ok("Браузер Microsoft Edge удалён штатным деинсталлятором.")
	res.official = true
}

// killEdgeFolderWebViews stops WebView2 processes that run from the Edge
// folder itself (they would keep its files locked). WebView2 processes
// started from the separate EdgeWebView runtime are left alone.
func killEdgeFolderWebViews() {
	ps := filepath.Join(sysRoot(), `System32\WindowsPowerShell\v1.0\powershell.exe`)
	script := `Get-Process msedgewebview2 -ErrorAction SilentlyContinue | ` +
		`Where-Object { $_.Path -like '*\Microsoft\Edge\*' } | ` +
		`Stop-Process -Force -ErrorAction SilentlyContinue`
	_, _ = runCmd(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
}

// forcedRemoval deletes the Edge directories by force.
func forcedRemoval(e *edgeInfo, res *result) {
	step("Принудительная очистка")
	res.forced = true
	info("Удаляю папки Microsoft Edge целиком (вместе с Beta/Dev/Canary, если они есть).")
	killEdgeFolderWebViews()

	roots := append([]edgeRoot{}, e.Roots...)
	roots = append(roots, edgeRoots()...)
	seen := map[string]bool{}
	for _, r := range roots {
		key := strings.ToLower(r.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		// The per-user folder also holds the profile data, so only its
		// Application subfolder is removed here.
		target := r.Path
		if r.PerUser {
			target = filepath.Join(r.Path, "Application")
		}
		if !dirExists(target) {
			continue
		}
		if err := forceRemoveDir(target); err != nil {
			fail("Не удалось удалить папку %s: %s", target, errText(err))
			res.dirsFailed = append(res.dirsFailed, target)
		} else {
			ok("Папка удалена: %s", target)
			res.dirsRemoved = append(res.dirsRemoved, target)
		}
	}
}

// removeLeftoverDirs deletes what is left of the Edge folders after the
// browser files are gone (for example an empty Application folder or the
// uninstaller itself). Folders that still contain a browser executable are
// left alone.
func removeLeftoverDirs(res *result) {
	step("Удаление оставшихся папок")
	n := 0
	for _, r := range edgeRoots() {
		target := r.Path
		if r.PerUser {
			target = filepath.Join(r.Path, "Application")
		}
		if !dirExists(target) {
			continue
		}
		if len(findEdgeExes(r.Path)) > 0 {
			info("Папка не удаляется: в ней остались файлы браузера (%s).", r.Path)
			continue
		}
		if err := forceRemoveDir(target); err != nil {
			fail("Не удалось удалить папку %s: %s", target, errText(err))
			res.dirsFailed = append(res.dirsFailed, target)
		} else {
			ok("Папка удалена: %s", target)
			res.dirsRemoved = append(res.dirsRemoved, target)
			n++
		}
	}
	if n == 0 {
		info("Оставшихся папок нет.")
	}
}

// removeAllowUninstall deletes the helper value that is set before running
// the official uninstaller.
func removeAllowUninstall() {
	for _, key := range []string{
		`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdateDev`,
		`HKLM\SOFTWARE\Microsoft\EdgeUpdateDev`,
	} {
		if _, err := regDeleteValue(key, "AllowUninstall"); err != nil {
			warn("Не удалось удалить %s\\AllowUninstall: %s", key, errText(err))
		}
	}
}

// removeEdgeCore deletes the Microsoft\EdgeCore folder, which holds engine
// files shared by Edge, WebView2 and Copilot. It is done only on request.
func removeEdgeCore(res *result) {
	step("Удаление общей папки EdgeCore")
	dirs := edgeCoreDirs()
	if len(dirs) == 0 {
		info("Папка EdgeCore не найдена.")
		return
	}
	killEdgeProcesses()
	for _, d := range dirs {
		if err := forceRemoveDir(d); err != nil {
			fail("Не удалось удалить папку %s: %s", d, errText(err))
			res.dirsFailed = append(res.dirsFailed, d)
		} else {
			ok("Папка удалена: %s", d)
			res.coreRemoved = true
		}
	}
}

func removeShortcuts(res *result) {
	step("Удаление ярлыков")
	var paths []string
	if v := os.Getenv("ProgramData"); v != "" {
		paths = append(paths, filepath.Join(v, `Microsoft\Windows\Start Menu\Programs\Microsoft Edge.lnk`))
	}
	if v := os.Getenv("AppData"); v != "" {
		paths = append(paths, filepath.Join(v, `Microsoft\Windows\Start Menu\Programs\Microsoft Edge.lnk`))
	}
	if v := os.Getenv("PUBLIC"); v != "" {
		paths = append(paths, filepath.Join(v, `Desktop\Microsoft Edge.lnk`))
	}
	if v := os.Getenv("USERPROFILE"); v != "" {
		paths = append(paths, filepath.Join(v, `Desktop\Microsoft Edge.lnk`))
	}
	for _, u := range userProfileDirs() {
		paths = append(paths,
			filepath.Join(u, `AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Microsoft Edge.lnk`),
			filepath.Join(u, `Desktop\Microsoft Edge.lnk`))
	}

	n := 0
	for _, p := range uniqueStrings(paths) {
		if !fileExists(p) {
			continue
		}
		if err := os.Remove(p); err != nil {
			fail("Не удалось удалить ярлык %s: %v", p, err)
		} else {
			ok("Ярлык удалён: %s", p)
			n++
		}
	}
	if n == 0 {
		info("Ярлыки Edge не найдены.")
	}
	res.shortcuts = n
}

// cleanupRegistry removes the registry entries of Edge. When forced is true,
// the entries of all channels and the file associations are removed as well;
// otherwise only the stable browser entries are touched.
func cleanupRegistry(e *edgeInfo, forced bool, res *result) {
	step("Очистка записей реестра")
	keys := []string{
		`HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Microsoft Edge`,
		`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Microsoft Edge`,
		`HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`,
		`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`,
		`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + edgeStableGUID,
		`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\ClientState\` + edgeStableGUID,
		`HKLM\SOFTWARE\Microsoft\EdgeUpdate\Clients\` + edgeStableGUID,
		`HKLM\SOFTWARE\Microsoft\EdgeUpdate\ClientState\` + edgeStableGUID,
	}
	if forced {
		for _, k := range e.Uninstall {
			keys = append(keys, k.Path)
		}
		// All Edge channels (stable, beta, dev, canary), but never WebView2.
		for _, guid := range edgeChannelGUIDs {
			for _, base := range []string{
				`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate`,
				`HKLM\SOFTWARE\Microsoft\EdgeUpdate`,
				`HKCU\SOFTWARE\Microsoft\EdgeUpdate`,
			} {
				keys = append(keys, base+`\Clients\`+guid, base+`\ClientState\`+guid)
			}
		}
		for _, c := range findEdgeUpdateClients() {
			keys = append(keys, c)
			if i := strings.LastIndex(c, `\Clients\`); i >= 0 {
				keys = append(keys, c[:i]+`\ClientState\`+c[i+len(`\Clients\`):])
			}
		}
		keys = append(keys,
			`HKCU\SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`,
			`HKLM\SOFTWARE\Clients\StartMenuInternet\Microsoft Edge`,
			`HKLM\SOFTWARE\WOW6432Node\Clients\StartMenuInternet\Microsoft Edge`,
			`HKLM\SOFTWARE\Classes\MSEdgeHTM`,
			`HKLM\SOFTWARE\Classes\MSEdgePDF`,
			`HKLM\SOFTWARE\Classes\MSEdgeMHT`,
			`HKLM\SOFTWARE\Classes\microsoft-edge`,
		)
	}

	n := 0
	for _, key := range uniqueStrings(keys) {
		deleted, err := regDeleteTree(key)
		switch {
		case err != nil:
			fail("Не удалось удалить раздел %s: %s", key, errText(err))
		case deleted:
			ok("Раздел удалён: %s", key)
			n++
		}
	}
	if forced {
		for _, key := range []string{
			`HKLM\SOFTWARE\RegisteredApplications`,
			`HKLM\SOFTWARE\WOW6432Node\RegisteredApplications`,
		} {
			deleted, err := regDeleteValue(key, "Microsoft Edge")
			switch {
			case err != nil:
				fail("Не удалось удалить параметр %s\\Microsoft Edge: %s", key, errText(err))
			case deleted:
				ok("Параметр удалён: %s\\Microsoft Edge", key)
				n++
			}
		}
	}
	if n == 0 {
		info("Записи реестра Edge не найдены или уже были удалены.")
	}
	res.regRemoved = n
}

// deleteUserData removes the Edge profile data (bookmarks, passwords,
// history, cookies) of every user account.
func deleteUserData(res *result) {
	step("Удаление данных профилей")
	var dirs []string
	for _, u := range userProfileDirs() {
		dirs = append(dirs,
			filepath.Join(u, "AppData", "Local", "Microsoft", "Edge"),
			filepath.Join(u, "AppData", "Roaming", "Microsoft", "Edge"))
	}
	if v := os.Getenv("LocalAppData"); v != "" {
		dirs = append(dirs, filepath.Join(v, "Microsoft", "Edge"))
	}
	if v := os.Getenv("AppData"); v != "" {
		dirs = append(dirs, filepath.Join(v, "Microsoft", "Edge"))
	}

	n := 0
	for _, d := range uniqueStrings(dirs) {
		if !dirExists(d) {
			continue
		}
		if err := forceRemoveDir(d); err != nil {
			fail("Не удалось удалить %s: %s", d, errText(err))
		} else {
			ok("Удалено: %s", d)
			n++
		}
	}
	if deleted, err := regDeleteTree(`HKCU\Software\Microsoft\Edge`); err != nil {
		fail("Не удалось удалить раздел HKCU\\Software\\Microsoft\\Edge: %s", errText(err))
	} else if deleted {
		ok("Раздел удалён: HKCU\\Software\\Microsoft\\Edge")
		n++
	}
	if n == 0 {
		info("Данные профилей не найдены.")
	}
	res.dataDeleted = true
}

type regDWORD struct {
	key   string
	name  string
	value uint32
}

// blockItems returns the registry values that prevent Edge from being
// installed again. They apply to the Edge browser only, not to WebView2.
func blockItems() []regDWORD {
	return []regDWORD{
		{`HKLM\SOFTWARE\Microsoft\EdgeUpdate`, "DoNotUpdateToEdgeWithChromium", 1},
		{`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate`, "DoNotUpdateToEdgeWithChromium", 1},
		{`HKLM\SOFTWARE\Policies\Microsoft\EdgeUpdate`, "Install" + edgeStableGUID, 0},
		{`HKLM\SOFTWARE\WOW6432Node\Policies\Microsoft\EdgeUpdate`, "Install" + edgeStableGUID, 0},
	}
}

func blockReinstall(res *result) {
	step("Блокировка повторной установки")
	failed := 0
	for _, it := range blockItems() {
		if err := regAddDWORD(it.key, it.name, it.value); err != nil {
			fail("Не удалось задать %s\\%s: %s", it.key, it.name, errText(err))
			failed++
		} else {
			ok("Задано: %s\\%s = %d", it.key, it.name, it.value)
		}
	}
	if failed == 0 {
		res.blocked = true
		info("Заданы параметры, запрещающие установку Edge через Edge Update.")
	} else {
		warn("Блокировка установлена не полностью.")
	}
}

// unblock removes the reinstall block (and the helper value of the uninstaller).
func unblock() int {
	step("Снятие блокировки повторной установки")
	items := blockItems()
	items = append(items,
		regDWORD{`HKLM\SOFTWARE\Microsoft\EdgeUpdateDev`, "AllowUninstall", 0},
		regDWORD{`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdateDev`, "AllowUninstall", 0},
	)
	failed := 0
	for _, it := range items {
		deleted, err := regDeleteValue(it.key, it.name)
		switch {
		case err != nil:
			fail("Не удалось удалить %s\\%s: %s", it.key, it.name, errText(err))
			failed++
		case deleted:
			ok("Удалено: %s\\%s", it.key, it.name)
		}
	}
	if failed == 0 {
		ok("Блокировка снята. Edge можно установить заново с сайта Microsoft.")
		return 0
	}
	return 1
}

func summary(e *edgeInfo, res *result) int {
	step("Итог")
	still := edgeExesPresent()
	if still {
		fail("Microsoft Edge всё ещё присутствует в системе.")
		for _, d := range res.dirsFailed {
			info("Не удалось удалить папку: %s", d)
		}
		info("Перезагрузите компьютер и запустите программу ещё раз.")
	} else {
		ok("Microsoft Edge удалён с этого компьютера.")
	}

	if res.restore {
		info("Точка восстановления: создана.")
	}
	if res.official {
		info("Штатное удаление: выполнено успешно.")
	}
	if len(res.dirsRemoved) > 0 {
		info("Принудительно удалено папок: %d.", len(res.dirsRemoved))
	}
	if res.dataDeleted {
		info("Данные профилей: удалены.")
	} else {
		info("Данные профилей: сохранены.")
	}
	if res.blocked {
		info("Повторная установка: задана блокировка (параметры реестра Edge Update).")
	} else {
		info("Повторная установка: блокировка не задавалась.")
	}
	if res.coreRemoved {
		info("Папка EdgeCore: удалена.")
	} else if len(edgeCoreDirs()) > 0 {
		info("Папка EdgeCore: не затрагивалась (общие файлы WebView2 и Copilot).")
	}

	say("")
	info("Microsoft Edge WebView2 не затрагивался.")
	info("Рекомендуется перезагрузить компьютер.")
	info("Если значок Edge остался на панели задач — открепите его вручную.")
	if e.Legacy {
		warn("В Windows 10 остаётся встроенный устаревший браузер Edge (EdgeHTML) — он не удалялся.")
	}
	info("Крупные обновления Windows могут вернуть Edge — тогда запустите программу ещё раз.")
	if res.blocked {
		info("Снять блокировку повторной установки можно параметром -unblock.")
	}
	if logFile != nil {
		info("Подробный журнал: %s", logFile.Name())
	}

	if still {
		return 1
	}
	return 0
}
