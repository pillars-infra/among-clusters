// Command pillars is Pillars for Windows: an icon in the notification area with
// a menu, and no window. The menu is in internal/desktop. The connection runs in
// this program, so however it ends, nothing stays shared.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/re8ch/among-clusters/internal/desktop"
	"github.com/re8ch/among-clusters/internal/edgenode"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func main() {
	runtime.LockOSThread() // Windows ties the window and its messages to one thread
	if err := run(); err != nil {
		text, _ := windows.UTF16PtrFromString(err.Error())
		title, _ := windows.UTF16PtrFromString("Pillars")
		if os.Getenv("PILLARS_CHECK") == "" {
			_, _ = windows.MessageBox(0, text, title, windows.MB_ICONERROR)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	check := os.Getenv("PILLARS_CHECK")
	if check == "" {
		name, _ := windows.UTF16PtrFromString(`Local\org.amocls.pillars`)
		// Opening Pillars again shows the menu of the one that runs.
		if _, err := windows.CreateMutex(nil, false, name); errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return showRunning()
		}
	}
	directory, err := edgenode.DefaultNodeDirectory()
	if err != nil {
		return err
	}
	shell, err := newTray()
	if err != nil {
		return err
	}
	defer shell.close()
	language, _, _ := getUserDefaultUILanguage.Call()
	chinese := language&0x3ff == 0x04 // LANG_CHINESE
	if value := os.Getenv("PILLARS_LANGUAGE"); value != "" {
		chinese = value == "zh"
	}
	var failure error
	shell.app = desktop.Start(edgenode.OpenNode(directory), shell, chinese, func() {
		if check != "" {
			if failure = shell.check(check); os.Getenv("PILLARS_CHECK_STAY") == "" {
				shell.Quit()
			}
		} else if !shell.app.Joined() {
			shell.popUp() // nothing else tells a new owner where the app is
		}
	})
	defer shell.app.Stop()
	shell.loop()
	return failure
}

func (s *tray) Open(page string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	target, err := windows.UTF16PtrFromString(page)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}

func command() string {
	path, _ := os.Executable()
	return `"` + path + `"`
}

func (s *tray) OpensAtLogin() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetStringValue("Pillars")
	return err == nil && strings.EqualFold(value, command())
}

func (s *tray) SetOpensAtLogin(on bool) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if on {
		return key.SetStringValue("Pillars", command())
	}
	if err = key.DeleteValue("Pillars"); errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

// check writes the menu to a folder, then the menu for the sample.json in it,
// which has every part of a menu that is in use.
func (s *tray) check(folder string) error {
	var services []string
	for _, service := range edgenode.LocalServices(s.life) {
		services = append(services, fmt.Sprintf("%s:%d", service.Program, service.Port))
	}
	text := fmt.Sprintf("version: %s, icon: %v, found: %s\nmenu:\n%s", edgenode.Version, s.shown, strings.Join(services, " "), desktop.Text(s.app.Items()))
	raw, err := os.ReadFile(filepath.Join(folder, "sample.json"))
	if err == nil {
		err = s.app.Sample(raw)
	}
	if err != nil {
		return err
	}
	text += "sample menu:\n" + desktop.Text(s.app.Items())
	// The real menu must take every item, and every icon must be in the program.
	menu, err := s.build(s.app.Items(), &[]func(){})
	if err != nil {
		return err
	}
	destroyMenu.Call(menu)
	for _, mark := range desktop.Marks {
		if s.icons[mark] == 0 {
			return fmt.Errorf("the icon %q is missing", mark)
		}
	}
	return os.WriteFile(filepath.Join(folder, "menu.txt"), []byte(text), 0o600)
}
