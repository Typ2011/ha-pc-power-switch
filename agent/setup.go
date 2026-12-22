package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

// The scheduled task and the firewall rules carry this name.
const taskName = "PC-Power-Switch"

// The second trigger retries every minute, because Task Scheduler may not count a nonzero
// exit code as a failure. IgnoreNew makes it a no-op while the agent is running.
const taskXML = `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers>
    <BootTrigger><Enabled>true</Enabled></BootTrigger>
    <TimeTrigger>
      <Repetition><Interval>PT1M</Interval></Repetition>
      <StartBoundary>2026-01-01T00:00:00</StartBoundary>
      <Enabled>true</Enabled>
    </TimeTrigger>
  </Triggers>
  <Principals><Principal id="Author"><UserId>S-1-5-18</UserId><RunLevel>HighestAvailable</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure><Interval>PT1M</Interval><Count>999</Count></RestartOnFailure>
  </Settings>
  <Actions Context="Author"><Exec><Command>"%s"</Command></Exec></Actions>
</Task>`

var (
	user32         = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "user32.dll"))
	messageBox     = user32.NewProc("MessageBoxW")
	shell32        = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "shell32.dll"))
	isAdmin        = shell32.NewProc("IsUserAnAdmin")
	shellExecute   = shell32.NewProc("ShellExecuteW")
	ole32          = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "ole32.dll"))
	coInitialize   = ole32.NewProc("CoInitializeEx")
	createInstance = ole32.NewProc("CoCreateInstance")
	oleaut32       = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "oleaut32.dll"))
	freeString     = oleaut32.NewProc("SysFreeString")
	uiLanguage     = syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage")
)

// runSetup does the parts of the installation that the setup wizard cannot do itself.
// It prints results and errors for the wizard and returns the exit code.
func runSetup(action string) int {
	exe, err := os.Executable()
	if err == nil {
		switch action {
		case "install":
			err = install(exe)
		case "network":
			err = offerPrivateNetworks()
		case "reset":
			err = reset(exe)
		case "uninstall":
			stopAgent()
			system("schtasks.exe", `/Delete /F /TN `+taskName)
			deleteFirewallRules()
		default:
			err = fmt.Errorf("unknown setup action %q", action)
		}
	}
	if err != nil {
		fmt.Println(err)
		return 1
	}
	return 0
}

// system runs a Windows tool. The arguments are passed as they are, because netsh has its own quoting rules.
func system(tool, args string) error {
	path := filepath.Join(os.Getenv("SystemRoot"), "System32", tool)
	cmd := exec.Command(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CmdLine: `"` + path + `" ` + args}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w\n%s", tool, err, out)
	}
	return nil
}

// stopAgent ignores errors: the agent may not be installed or not be running.
func stopAgent() {
	system("schtasks.exe", "/Change /DISABLE /TN "+taskName) // or its one-minute trigger restarts the agent
	system("schtasks.exe", "/End /TN "+taskName)
	system("taskkill.exe", fmt.Sprintf(`/F /IM pc-power-switch.exe /FI "PID ne %d"`, os.Getpid()))
	time.Sleep(time.Second)
}

func deleteFirewallRules() {
	system("netsh.exe", "advfirewall firewall delete rule name="+taskName)
	system("netsh.exe", "advfirewall firewall delete rule name="+taskName+"-Discovery")
}

func install(exe string) error {
	dir := filepath.Dir(exe)
	// The agent writes the key into this file, so it must exist with the restricted ACL. Empty means pairing mode.
	keyFile := filepath.Join(dir, "key.txt")
	f, err := os.OpenFile(keyFile, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	// SYSTEM and Administrators, as SIDs because their names are translated.
	if err := system("icacls.exe", `"`+keyFile+`" /inheritance:r /grant:r *S-1-5-18:F *S-1-5-32-544:F /q`); err != nil {
		return err
	}

	taskFile := filepath.Join(dir, "task.xml")
	if err := os.WriteFile(taskFile, taskDefinition(exe), 0o600); err != nil {
		return err
	}
	defer os.Remove(taskFile)
	if err := system("schtasks.exe", `/Create /F /TN `+taskName+` /XML "`+taskFile+`"`); err != nil {
		return err
	}

	deleteFirewallRules()
	for name, protocol := range map[string]string{taskName: "TCP", taskName + "-Discovery": "UDP"} {
		if err := system("netsh.exe", "advfirewall firewall add rule name="+name+" dir=in action=allow protocol="+protocol+
			` localport=9770 program="`+exe+`" profile=private,domain remoteip=localsubnet`); err != nil {
			return err
		}
	}
	paired, err := startAgent(dir)
	if err != nil {
		return err
	}
	if paired {
		fmt.Println("paired")
	} else {
		fmt.Println("pairing")
		fmt.Println(lanIP())
	}
	return nil
}

// taskDefinition returns the task as UTF-16 with a byte order mark, which schtasks expects.
func taskDefinition(exe string) []byte {
	escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(exe)
	data := []byte{0xFF, 0xFE}
	for _, unit := range utf16.Encode([]rune(fmt.Sprintf(taskXML, escaped))) {
		data = append(data, byte(unit), byte(unit>>8))
	}
	return data
}

// startAgent starts the task and waits until the agent answers.
func startAgent(dir string) (paired bool, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, "key.txt"))
	if err != nil {
		return false, err
	}
	key := strings.TrimSpace(string(raw))
	if err := system("schtasks.exe", "/Change /ENABLE /TN "+taskName); err != nil {
		return false, err
	}
	if err := system("schtasks.exe", "/Run /TN "+taskName); err != nil {
		return false, err
	}
	for range 10 {
		time.Sleep(time.Second)
		if err = checkAgent("http://127.0.0.1:9770", key); err == nil {
			return key != "", nil
		}
	}
	log, _ := os.ReadFile(filepath.Join(dir, "agent.log"))
	return false, fmt.Errorf("the program does not answer: %w\n%s", err, log)
}

func checkAgent(url, key string) error {
	request, err := http.NewRequest("GET", url+"/status", nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	client := http.Client{Timeout: 2 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	want := http.StatusOK
	if key == "" {
		want = http.StatusUnauthorized // in pairing mode no key is valid, so this proves that the agent is running
	}
	if response.StatusCode != want {
		return fmt.Errorf("unexpected answer %s", response.Status)
	}
	return nil
}

// lanIP returns the address this PC uses towards its router.
func lanIP() string {
	// Connecting a UDP socket sends nothing, but selects the local address.
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return "?"
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// reset puts this PC back into pairing mode. The Start menu entry runs it without admin rights.
func reset(exe string) error {
	if admin, _, _ := isAdmin.Call(); admin == 0 {
		verb, _ := syscall.UTF16PtrFromString("runas")
		file, err := syscall.UTF16PtrFromString(exe)
		if err != nil {
			return err
		}
		args, _ := syscall.UTF16PtrFromString("-setup reset")
		shellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(args)), 0, 1)
		return nil
	}
	if !ask(translate("Disconnect this PC from Home Assistant and pair it again?",
		"Verbindung zu Home Assistant trennen und diesen PC neu koppeln?")) {
		return nil
	}
	stopAgent()
	dir := filepath.Dir(exe)
	err := writeKey(filepath.Join(dir, "key.txt"), "")
	_, startErr := startAgent(dir) // even if the key could not be cleared, the agent must run again
	if err = errors.Join(err, startErr); err != nil {
		show(translate("That did not work:", "Das hat nicht geklappt:")+"\n\n"+err.Error(), 0x10) // MB_ICONERROR
		return err
	}
	show(translate(`This PC is ready. Now add "PC Power Switch" in Home Assistant.`,
		`Dieser PC ist bereit. Füge in Home Assistant jetzt "PC Power Switch" hinzu.`), 0x40) // MB_ICONINFORMATION
	return nil
}

func translate(english, german string) string {
	if language, _, _ := uiLanguage.Call(); language&0x3FF == 0x07 {
		return german
	}
	return english
}

func ask(text string) bool {
	return show(text, 0x4|0x20) == 6 // MB_YESNO | MB_ICONQUESTION, IDYES
}

func show(text string, style uintptr) uintptr {
	title, _ := syscall.UTF16PtrFromString("PC Power Switch")
	message, err := syscall.UTF16PtrFromString(strings.ReplaceAll(text, "\x00", ""))
	if err != nil {
		return 0
	}
	const foregroundTopmost = 0x10000 | 0x40000
	answer, _, _ := messageBox.Call(0, uintptr(unsafe.Pointer(message)), uintptr(unsafe.Pointer(title)), style|foregroundTopmost)
	return answer
}

// comObject is a pointer to a COM interface. Methods are called by their position in the interface.
type comObject struct{ methods *[32]uintptr }

func (o *comObject) call(method int, args ...uintptr) error {
	result, _, _ := syscall.SyscallN(o.methods[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(result) < 0 {
		return fmt.Errorf("network list: error 0x%08X", uint32(result))
	}
	return nil
}

func (o *comObject) release() { o.call(2) }

type network struct {
	*comObject // INetwork
	name       string
}

func (n network) makePrivate() error { return n.call(19, 1) } // SetCategory(NLM_NETWORK_CATEGORY_PRIVATE)

// publicNetworks returns the networks with internet access that Windows treats as public.
// Virtual adapters are often public too, but do not matter.
func publicNetworks() ([]network, error) {
	coInitialize.Call(0, 0)
	classID := syscall.GUID{Data1: 0xDCB00C01, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
	interfaceID := classID
	interfaceID.Data1 = 0xDCB00000 // INetworkListManager
	var manager, list *comObject
	const clsctxAll = 0x17
	if result, _, _ := createInstance.Call(uintptr(unsafe.Pointer(&classID)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&interfaceID)), uintptr(unsafe.Pointer(&manager))); int32(result) < 0 {
		return nil, fmt.Errorf("network list: error 0x%08X", uint32(result))
	}
	defer manager.release()
	const connected = 1
	if err := manager.call(7, connected, uintptr(unsafe.Pointer(&list))); err != nil { // GetNetworks
		return nil, err
	}
	defer list.release()

	var found []network
	for {
		var item *comObject
		var count uint32
		if err := list.call(8, 1, uintptr(unsafe.Pointer(&item)), uintptr(unsafe.Pointer(&count))); err != nil { // Next
			return found, err
		}
		if count == 0 {
			return found, nil
		}
		var name *uint16
		var internet int16
		var category int32
		err := errors.Join(
			item.call(7, uintptr(unsafe.Pointer(&name))),      // GetName
			item.call(15, uintptr(unsafe.Pointer(&internet))), // IsConnectedToInternet
			item.call(18, uintptr(unsafe.Pointer(&category)))) // GetCategory
		if err != nil || internet == 0 || category != 0 {
			item.release()
			continue
		}
		var text []uint16
		for p := name; p != nil && *p != 0; p = (*uint16)(unsafe.Add(unsafe.Pointer(p), 2)) {
			text = append(text, *p)
		}
		freeString.Call(uintptr(unsafe.Pointer(name)))
		found = append(found, network{item, string(utf16.Decode(text))})
	}
}

func offerPrivateNetworks() error {
	runtime.LockOSThread() // COM is set up per thread
	networks, err := publicNetworks()
	for _, n := range networks {
		if ask(fmt.Sprintf(translate(
			"Windows treats the network \"%s\" as public. Home Assistant cannot reach this PC that way.\n\nIs this your home network, and should it be set to private?",
			"Windows behandelt das Netzwerk \"%s\" als öffentlich. Home Assistant kann diesen PC so nicht erreichen.\n\nIst das dein Heimnetz, und soll es auf privat umgestellt werden?"), n.name)) {
			err = errors.Join(err, n.makePrivate())
		}
		n.release()
	}
	return err
}
