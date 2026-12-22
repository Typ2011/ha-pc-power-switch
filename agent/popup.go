package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const popupSeconds = 60

var (
	wtsapi32          = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "wtsapi32.dll"))
	enumerateSessions = wtsapi32.NewProc("WTSEnumerateSessionsW")
	querySession      = wtsapi32.NewProc("WTSQuerySessionInformationW")
	sendMessage       = wtsapi32.NewProc("WTSSendMessageW")
	freeMemory        = wtsapi32.NewProc("WTSFreeMemory")
	queryUserToken    = wtsapi32.NewProc("WTSQueryUserToken")

	userenv            = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "userenv.dll"))
	createEnvironment  = userenv.NewProc("CreateEnvironmentBlock")
	destroyEnvironment = userenv.NewProc("DestroyEnvironmentBlock")
)

// askUser shows the pairing window, or a plain message box if the window cannot be shown.
func askUser(ip, code string) (bool, error) {
	started := time.Now()
	session, err := activeSession()
	if err != nil {
		return false, err
	}
	yes, err := showWindow(session, ip, code)
	if err == nil {
		return yes, nil
	}
	log.Print("pairing window failed, using a message box: ", err)
	left := popupSeconds - int(time.Since(started).Seconds())
	if left < 1 {
		return false, nil
	}
	return showMessageBox(session, "PC Power Switch", fmt.Sprintf(
		"Home Assistant at %s wants to turn this PC on and off.\n\nCode: %s\n\nClick Yes only if Home Assistant shows the same code.",
		ip, code), left)
}

// showWindow runs popup.ps1 on the user's desktop, with the user's rights instead of SYSTEM's.
func showWindow(session uint32, ip, code string) (bool, error) {
	var token syscall.Token
	if ok, _, err := queryUserToken.Call(uintptr(session), uintptr(unsafe.Pointer(&token))); ok == 0 {
		return false, fmt.Errorf("cannot get user token: %w", err)
	}
	defer token.Close()
	return runWindow(token, ip, code, popupSeconds)
}

func runWindow(token syscall.Token, ip, code string, seconds int) (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	var line []string
	for _, arg := range []string{
		powershell, "-NoProfile", "-NonInteractive", "-STA", "-ExecutionPolicy", "Bypass",
		"-File", filepath.Join(filepath.Dir(exe), "popup.ps1"),
		"-Ip", ip, "-Code", code, "-Seconds", strconv.Itoa(seconds),
	} {
		line = append(line, syscall.EscapeArg(arg))
	}
	app, err := syscall.UTF16PtrFromString(powershell)
	if err != nil {
		return false, err
	}
	commandLine, err := syscall.UTF16PtrFromString(strings.Join(line, " "))
	if err != nil {
		return false, err
	}

	var env *uint16
	if ok, _, err := createEnvironment.Call(uintptr(unsafe.Pointer(&env)), uintptr(token), 0); ok == 0 {
		return false, fmt.Errorf("cannot get user environment: %w", err)
	}
	defer destroyEnvironment.Call(uintptr(unsafe.Pointer(env)))

	// The desktop must be named, because the agent's own one in session 0 is invisible.
	desktop, _ := syscall.UTF16PtrFromString(`winsta0\default`)
	startup := syscall.StartupInfo{Desktop: desktop}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	const createNoWindow = 0x08000000 // hides the console, not the WPF window
	var process syscall.ProcessInformation
	err = syscall.CreateProcessAsUser(token, app, commandLine, nil, nil, false,
		syscall.CREATE_UNICODE_ENVIRONMENT|createNoWindow, env, nil, &startup, &process)
	if err != nil {
		return false, fmt.Errorf("cannot start pairing window: %w", err)
	}
	defer syscall.CloseHandle(process.Process)
	syscall.CloseHandle(process.Thread)

	// The window closes itself. The extra 5 seconds cover its start.
	event, err := syscall.WaitForSingleObject(process.Process, uint32(seconds+5)*1000)
	if err != nil {
		return false, err
	}
	if event == syscall.WAIT_TIMEOUT {
		syscall.TerminateProcess(process.Process, 1)
		return false, nil
	}
	var exitCode uint32
	if err := syscall.GetExitCodeProcess(process.Process, &exitCode); err != nil {
		return false, err
	}
	switch exitCode {
	case 6:
		return true, nil
	case 7:
		return false, nil
	}
	return false, fmt.Errorf("pairing window ended with exit code %d", exitCode)
}

// showMessageBox asks a Yes/No question on the user's desktop. A plain MessageBox
// would stay invisible, because the agent runs as SYSTEM in session 0.
func showMessageBox(session uint32, title, text string, seconds int) (bool, error) {
	titleUTF16, err := syscall.UTF16FromString(title)
	if err != nil {
		return false, err
	}
	textUTF16, err := syscall.UTF16FromString(text)
	if err != nil {
		return false, err
	}

	// MB_YESNO | MB_ICONQUESTION | MB_DEFBUTTON2 | MB_SETFOREGROUND | MB_TOPMOST
	const style = 0x4 | 0x20 | 0x100 | 0x10000 | 0x40000
	const idYes = 6
	var response uint32
	// Lengths are in bytes, without the terminating NUL.
	ok, _, err := sendMessage.Call(0, uintptr(session),
		uintptr(unsafe.Pointer(&titleUTF16[0])), uintptr(2*(len(titleUTF16)-1)),
		uintptr(unsafe.Pointer(&textUTF16[0])), uintptr(2*(len(textUTF16)-1)),
		style, uintptr(seconds), uintptr(unsafe.Pointer(&response)), 1)
	if ok == 0 {
		return false, fmt.Errorf("cannot show popup: %w", err)
	}
	return response == idYes, nil
}

// activeSession finds the session, local or RDP, of the user currently at the PC.
func activeSession() (uint32, error) {
	var list *struct {
		id    uint32
		name  *uint16
		state uint32
	}
	var count uint32
	ok, _, err := enumerateSessions.Call(0, 0, 1, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&count)))
	if ok == 0 {
		return 0, fmt.Errorf("cannot list sessions: %w", err)
	}
	defer freeMemory.Call(uintptr(unsafe.Pointer(list)))

	const wtsActive, wtsUserName = 0, 5
	for _, s := range unsafe.Slice(list, count) {
		if s.state != wtsActive {
			continue
		}
		var user *uint16
		var size uint32
		ok, _, _ := querySession.Call(0, uintptr(s.id), wtsUserName, uintptr(unsafe.Pointer(&user)), uintptr(unsafe.Pointer(&size)))
		if ok == 0 {
			continue
		}
		signedIn := *user != 0 // the sign-in screen is active too, but has no user name
		freeMemory.Call(uintptr(unsafe.Pointer(user)))
		if signedIn {
			return s.id, nil
		}
	}
	return 0, errors.New("nobody is signed in to Windows")
}
