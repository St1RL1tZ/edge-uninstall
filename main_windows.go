//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"edgeuninstall/internal/logic"
)

const version = "1.0.0"

var (
	stdout  *conOut
	stdin   *conIn
	logFile *os.File
	opts    logic.Options
)

// ---------------------------------------------------------------------------
// Output helpers.
// ---------------------------------------------------------------------------

func logf(format string, a ...any) {
	if logFile == nil {
		return
	}
	fmt.Fprintf(logFile, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
}

func say(format string, a ...any) {
	fmt.Fprintf(stdout, format+"\n", a...)
}

func info(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	fmt.Fprintf(stdout, "  %s\n", msg)
	logf("INFO: %s", msg)
}

func ok(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	stdout.setColor(colGreen)
	fmt.Fprintf(stdout, "  [OK] %s\n", msg)
	stdout.resetColor()
	logf("OK: %s", msg)
}

func warn(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	stdout.setColor(colYellow)
	fmt.Fprintf(stdout, "  [!] %s\n", msg)
	stdout.resetColor()
	logf("WARN: %s", msg)
}

func fail(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	stdout.setColor(colRed)
	fmt.Fprintf(stdout, "  [X] %s\n", msg)
	stdout.resetColor()
	logf("FAIL: %s", msg)
}

func step(title string) {
	stdout.setColor(colCyan)
	fmt.Fprintf(stdout, "\n=== %s ===\n", title)
	stdout.resetColor()
	logf("STEP: %s", title)
}

func banner() {
	stdout.setColor(colCyan)
	say("============================================================")
	say("  Удаление Microsoft Edge  (edge-uninstall v%s)", version)
	say("============================================================")
	stdout.resetColor()
}

func printUsage() {
	say("Использование: EdgeUninstall.exe [параметры]")
	say("")
	say("Параметры (можно писать с «-», «--» или «/», регистр не важен):")
	say("  -y                  без вопросов (для автоматического запуска)")
	say("  -force              разрешить принудительную очистку, если штатный")
	say("                      деинсталлятор не сработал")
	say("  -no-force           никогда не делать принудительную очистку")
	say("  -delete-data        удалить данные профилей всех пользователей")
	say("                      (закладки, пароли, историю, cookies)")
	say("  -keep-data          не удалять данные профилей")
	say("  -block-reinstall    заблокировать повторную установку Edge")
	say("  -no-block           не блокировать повторную установку")
	say("  -no-restore-point   не создавать точку восстановления")
	say("  -remove-edgecore    дополнительно удалить общую папку EdgeCore")
	say("                      (риск для WebView2, Copilot и виджетов)")
	say("  -dry-run            только показать, что будет сделано; ничего не менять")
	say("  -unblock            снять блокировку повторной установки")
	say("  -help               показать эту справку")
	say("")
	say("Пример полного удаления без вопросов:")
	say("  EdgeUninstall.exe -y -force -delete-data -block-reinstall")
}

// askYesNo asks a yes/no question. The answer may be y/yes/д/да or n/no/н/нет.
func askYesNo(question string, def bool) bool {
	suffix := " [y/N] "
	if def {
		suffix = " [Y/n] "
	}
	for {
		stdout.setColor(colYellow)
		fmt.Fprint(stdout, question+suffix)
		stdout.resetColor()
		line, err := stdin.ReadLine()
		if err != nil {
			fmt.Fprintln(stdout)
			logf("Ввод недоступен (%v), ответ по умолчанию: %v", err, def)
			return def
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		switch answer {
		case "y", "yes", "д", "да", "1":
			logf("ВОПРОС: %s -> да", question)
			return true
		case "n", "no", "н", "нет", "0":
			logf("ВОПРОС: %s -> нет", question)
			return false
		case "":
			logf("ВОПРОС: %s -> по умолчанию (%v)", question, def)
			return def
		}
		say("  Введите y (да) или n (нет).")
	}
}

func pauseIfNeeded() {
	if opts.Yes || stdin == nil || !stdin.isCon {
		return
	}
	stdout.resetColor()
	fmt.Fprint(stdout, "\nНажмите Enter для выхода...")
	_, _ = stdin.ReadLine()
	fmt.Fprintln(stdout)
}

// ---------------------------------------------------------------------------
// Log file.
// ---------------------------------------------------------------------------

func openLog() {
	name := "edge-uninstall.log"
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Dir(exe))
	}
	candidates = append(candidates, os.TempDir())
	for _, dir := range candidates {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			logFile = f
			return
		}
	}
}

func closeLog() {
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
}

// ---------------------------------------------------------------------------
// Main flow.
// ---------------------------------------------------------------------------

func main() {
	stdout = newConOut(os.Stdout, syscall.STD_OUTPUT_HANDLE)
	stdin = newConIn(os.Stdin, syscall.STD_INPUT_HANDLE)

	parsed, err := logic.ParseArgs(os.Args[1:])
	if err != nil {
		stdout.setColor(colRed)
		say("Ошибка в параметрах: %s", errText(err))
		stdout.resetColor()
		printUsage()
		pauseIfNeeded()
		os.Exit(2)
	}
	opts = parsed

	if opts.Help {
		printUsage()
		return
	}

	if !opts.DryRun && !isAdmin() {
		say("Для удаления нужны права администратора.")
		say("Запускаю программу ещё раз от имени администратора — подтвердите запрос UAC.")
		if err := relaunchElevated(os.Args[1:]); err != nil {
			stdout.setColor(colRed)
			say("Не удалось получить права администратора: %s", errText(err))
			stdout.resetColor()
			pauseIfNeeded()
			os.Exit(3)
		}
		return
	}

	openLog()
	logf("==== edge-uninstall v%s, %s, параметры: %v", version, time.Now().Format(time.RFC3339), os.Args[1:])
	code := run()
	logf("==== завершено с кодом %d", code)
	closeLog()

	stdout.resetColor()
	pauseIfNeeded()
	os.Exit(code)
}

func run() int {
	banner()
	info("Система: %s", osDescription())
	if opts.DryRun {
		warn("Пробный запуск: программа только покажет план и ничего не изменит.")
	}

	step("Поиск Microsoft Edge")
	e := detectEdge()
	printDetected(e)

	if opts.Unblock {
		return unblock()
	}

	if !e.Found() {
		ok("Microsoft Edge не найден — удалять нечего.")
		return 0
	}

	res := &result{}
	installed := e.Installed()
	if !installed {
		warn("Браузер не установлен, но найдены остатки файлов или записей реестра.")
	}

	if opts.DryRun {
		res.deleteData = opts.DeleteData
		res.block = opts.Block
		res.removeCore = opts.RemoveEdgeCore
		printPlan(e, res, installed)
		ok("Пробный запуск завершён, изменения не вносились.")
		return 0
	}

	if opts.Yes {
		res.deleteData = opts.DeleteData
		res.block = opts.Block
		res.removeCore = opts.RemoveEdgeCore
	} else if !confirmPlan(e, res, installed) {
		info("Отменено пользователем.")
		return 2
	}

	if !createRestorePoint(res) {
		info("Отменено пользователем.")
		return 2
	}

	forced := false
	if !installed {
		// Only leftovers were found; the user has already confirmed their removal.
		forcedRemoval(e, res)
		forced = true
	} else {
		stopProcesses()
		officialUninstall(e, res)
		if edgeExesPresent() {
			showRemaining(findRemainingExes())
			switch {
			case opts.NoForce:
				fail("Штатное удаление не сработало, а принудительная очистка отключена (-no-force).")
			case opts.Force:
				forcedRemoval(e, res)
				forced = true
			case askYesNo("В системе остались файлы Microsoft Edge. Выполнить принудительную очистку (удалить папки Edge и записи реестра)?", false):
				forcedRemoval(e, res)
				forced = true
			default:
				warn("Принудительная очистка отменена — браузер оставлен без изменений.")
			}
		}
	}

	if forced || !edgeExesPresent() {
		removeLeftoverDirs(res)
		removeShortcuts(res)
		cleanupRegistry(e, forced, res)
	} else {
		// The browser was left in place, so nothing else is touched either.
		warn("Ярлыки, записи реестра и данные профилей не изменялись, так как браузер остался установленным.")
		removeAllowUninstall()
		return summary(e, res)
	}

	if res.deleteData {
		deleteUserData(res)
	}
	if res.block {
		blockReinstall(res)
	}
	if res.removeCore && !edgeExesPresent() {
		removeEdgeCore(res)
	}
	removeAllowUninstall()

	return summary(e, res)
}

func printDetected(e *edgeInfo) {
	if len(e.Exes) == 0 {
		info("Файлы браузера не найдены.")
	} else {
		for _, p := range e.Exes {
			info("Найден файл: %s", p)
		}
	}
	for _, k := range e.Uninstall {
		info("Запись в «Приложениях»: %s", displayName(k))
	}
	if e.Setup != "" {
		info("Штатный деинсталлятор: %s", e.Setup)
	}
	if e.Legacy {
		info("Также присутствует устаревший Edge (EdgeHTML), встроенный в Windows 10.")
	}
}

func displayName(k logic.RegKey) string {
	if v := k.Values["displayname"]; v != "" {
		return v
	}
	return logic.LastComponent(k.Path)
}

// confirmPlan shows the warning and asks the user what to do.
func confirmPlan(e *edgeInfo, res *result, installed bool) bool {
	say("")
	stdout.setColor(colYellow)
	say("ВНИМАНИЕ! Microsoft Edge — системный компонент Windows.")
	say("Microsoft не поддерживает его полное удаление (кроме региона ЕЭЗ),")
	say("поэтому программа действует так:")
	say("  1. Сначала запускает штатный деинсталлятор Edge.")
	say("  2. Если он не сработал — принудительно удаляет папки и записи реестра.")
	say("Возможные последствия:")
	say("  • Перестанут работать виджеты, PWA-приложения и веб-поиск в Windows.")
	say("  • Некоторые программы Microsoft могут работать некорректно.")
	say("  • Крупные обновления Windows могут вернуть Edge обратно.")
	stdout.resetColor()
	say("Microsoft Edge WebView2 (нужен Teams, Office и другим программам) НЕ затрагивается.")
	say("")

	question := "Начать удаление Microsoft Edge?"
	if !installed {
		question = "Удалить найденные остатки Microsoft Edge?"
	}
	if !askYesNo(question, false) {
		return false
	}

	if opts.DeleteData {
		res.deleteData = true
	} else if !opts.KeepData {
		res.deleteData = askYesNo("Удалить данные профилей ВСЕХ пользователей (закладки, пароли, история, cookies)?", false)
	}

	if opts.Block {
		res.block = true
	} else if !opts.NoBlock {
		say("  Блокировка задаёт параметры реестра, запрещающие установку Edge через Edge Update.")
		say("  На WebView2 она не влияет, но крупные обновления Windows могут вернуть Edge и так.")
		res.block = askYesNo("Включить блокировку повторной установки Edge?", false)
	}

	if opts.RemoveEdgeCore {
		res.removeCore = true
	} else if len(edgeCoreDirs()) > 0 {
		say("  В папке Microsoft\\EdgeCore лежат общие файлы движка WebView2 и Copilot.")
		say("  Её удаление может нарушить работу виджетов, Copilot, нового Outlook и поиска Windows.")
		res.removeCore = askYesNo("Удалить также папку EdgeCore?", false)
	}
	return true
}

// printPlan shows what would be done in dry-run mode.
func printPlan(e *edgeInfo, res *result, installed bool) {
	step("План действий (пробный запуск)")
	if opts.NoRestorePoint {
		info("1. Точка восстановления: не создаётся (-no-restore-point).")
	} else {
		info("1. Создать точку восстановления системы.")
	}
	if installed {
		info("2. Закрыть процессы Edge и остановить службы Edge Update.")
		if e.Setup != "" {
			info("3. Запустить штатный деинсталлятор:")
			info("     %s --uninstall --system-level --verbose-logging --force-uninstall", e.Setup)
		} else {
			info("3. Штатный деинсталлятор не найден.")
		}
	}
	info("4. Если браузер останется — принудительно удалить папки:")
	for _, root := range e.Roots {
		if root.PerUser {
			info("     %s", filepath.Join(root.Path, "Application"))
		} else {
			info("     %s", root.Path)
		}
	}
	info("   и записи реестра Microsoft Edge.")
	info("5. Удалить ярлыки Edge из меню «Пуск» и с рабочих столов.")
	if res.deleteData {
		info("6. Удалить данные профилей всех пользователей.")
	} else {
		info("6. Данные профилей (закладки, пароли, история) оставить.")
	}
	if res.block {
		info("7. Заблокировать повторную установку Edge.")
	} else {
		info("7. Блокировку повторной установки не включать.")
	}
	if res.removeCore {
		info("8. Удалить общую папку Microsoft\\EdgeCore.")
	} else if len(edgeCoreDirs()) > 0 {
		info("8. Папку Microsoft\\EdgeCore не трогать (общие файлы WebView2 и Copilot).")
	}
}
