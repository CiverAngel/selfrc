//go:build windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Installing SelfRC: the program goes to Program Files, a Windows service
// runs it from there (at every start, before anyone logs in, also at the
// lock screen), and it gets a Start menu entry, an entry in "Apps" to
// uninstall it, and a firewall rule so other devices can connect to it
// directly. The window asks for administrator rights and runs
// "SelfRC.exe install" for this; the desktop icon is the user's own choice
// afterwards (made by the window, no rights needed).

const (
	uninstKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\SelfRC`
	policyKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`
	homepage  = "https://github.com/CiverAngel/selfrc"
)

func installDir() string {
	pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil || pf == "" {
		pf = os.Getenv("ProgramFiles")
	}
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "SelfRC")
}

func installedExe() string { return filepath.Join(installDir(), "SelfRC.exe") }

// runningInstalled reports whether this is the installed copy.
func runningInstalled() bool {
	self, err := os.Executable()
	return err == nil && samePath(self, installedExe())
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func startMenuLink() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_CommonPrograms, 0)
	if err != nil {
		return ""
	}
	return filepath.Join(d, "SelfRC.lnk")
}

func publicDesktopLink() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_PublicDesktop, 0)
	if err != nil {
		return ""
	}
	return filepath.Join(d, "SelfRC.lnk")
}

// runInstall is "SelfRC.exe install [-from DIR] [-result FILE]".
func runInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	from := fs.String("from", "", "move this not-installed copy's login and settings into the installed one")
	result := fs.String("result", "", "write the outcome to this file (for the window)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !isAdmin() {
		return elevateSelf("install", args)
	}
	err := install(*from)
	report(*result, "安装", err)
	if err != nil {
		return 1
	}
	return 0
}

// runUninstall is "SelfRC.exe uninstall [-quiet] [-result FILE]" (also what
// "Apps" > SelfRC > Uninstall runs).
func runUninstall(args []string) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	quiet := fs.Bool("quiet", false, "do not ask first")
	result := fs.String("result", "", "write the outcome to this file (for the window)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *result == "" && !*quiet {
		if messageBox("要从这台电脑卸载 SelfRC 吗？\n\n卸载后，你的手机和别的电脑就不能再控制这台电脑了。", 0x4|0x30) != 6 { // MB_YESNO, IDYES
			return 1
		}
		args = append(args, "-quiet")
	}
	if !isAdmin() {
		return elevateSelf("uninstall", args)
	}
	err := uninstall()
	report(*result, "卸载", err)
	if err != nil {
		return 1
	}
	return 0
}

// elevateSelf runs the same command again as administrator.
func elevateSelf(cmd string, args []string) int {
	exe, err := os.Executable()
	if err != nil {
		return 1
	}
	code, err := runElevated(0, exe, append([]string{cmd}, args...))
	if err != nil {
		if !errors.Is(err, errCancelled) {
			messageBox(err.Error(), 0x10)
		}
		return 1
	}
	return int(code)
}

// report hands the outcome to the window (a file), or shows it.
func report(file, what string, err error) {
	if file != "" {
		msg := "ok"
		if err != nil {
			msg = err.Error()
		}
		os.WriteFile(file, []byte(msg), 0o644)
		return
	}
	if err != nil {
		messageBox(what+"没有完成："+err.Error(), 0x10)
	} else if what == "安装" {
		messageBox("SelfRC 装好了：开机自动运行，在开始菜单里打开。", 0x40)
	} else {
		messageBox("SelfRC 已经从这台电脑卸载。", 0x40)
	}
}

func install(from string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("打不开服务管理：%w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(svcName)
	if err == nil {
		defer s.Close()
		if err := stopService(s, 30*time.Second); err != nil {
			return fmt.Errorf("停不下正在运行的 SelfRC：%w", err)
		}
	} else {
		s = nil
	}

	exe := installedExe()
	if !samePath(self, exe) {
		if err := copyExe(self, exe); err != nil {
			return fmt.Errorf("复制程序失败：%w", err)
		}
	}

	sd := serviceDir()
	if err := os.MkdirAll(sd, 0o700); err != nil {
		return err
	}
	lockDir(sd, false)
	if from != "" {
		if err := migrate(from, sd); err != nil {
			return fmt.Errorf("搬登录信息失败：%w", err)
		}
	}

	cmdline := windows.EscapeArg(exe) + " service"
	if s == nil {
		s, err = m.CreateService(svcName, exe, mgr.Config{
			DisplayName: "SelfRC",
			Description: "让你自己的手机和电脑远程控制这台电脑（也包括锁屏时）。",
			StartType:   mgr.StartAutomatic,
		}, "service")
		if err != nil {
			return fmt.Errorf("建服务失败：%w", err)
		}
		defer s.Close()
	} else {
		c, err := s.Config()
		if err != nil {
			return err
		}
		c.BinaryPathName = cmdline
		c.StartType = mgr.StartAutomatic
		if err := s.UpdateConfig(c); err != nil {
			return fmt.Errorf("更新服务失败：%w", err)
		}
	}
	s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 24*60*60)

	allowSAS()
	firewall(exe)
	if l := startMenuLink(); l != "" {
		makeShortcut(l, exe, "SelfRC：控制你的手机和电脑，也让它们控制这台电脑")
	}
	writeUninstallEntry(exe)

	if err := s.Start(); err != nil {
		return fmt.Errorf("服务启动失败：%w", err)
	}
	return nil
}

func uninstall() error {
	var errs []string
	if m, err := mgr.Connect(); err == nil {
		if s, err := m.OpenService(svcName); err == nil {
			if err := stopService(s, 30*time.Second); err != nil {
				errs = append(errs, "停止服务："+err.Error())
			}
			if err := s.Delete(); err != nil {
				errs = append(errs, "删除服务："+err.Error())
			}
			s.Close()
		}
		m.Disconnect()
	} else {
		return fmt.Errorf("打不开服务管理：%w", err)
	}
	netsh("advfirewall", "firewall", "delete", "rule", "name=SelfRC")
	for _, l := range []string{startMenuLink(), publicDesktopLink(), userDesktopLink()} {
		if l != "" {
			os.Remove(l)
		}
	}
	restoreSAS()
	registry.DeleteKey(registry.LOCAL_MACHINE, uninstKey)
	// The login (Tailscale key) and the passcode go with it.
	if err := os.RemoveAll(serviceDir()); err != nil {
		errs = append(errs, "删除数据："+err.Error())
	}
	removeLater(installDir())
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "；"))
	}
	return nil
}

func stopService(s *mgr.Service, wait time.Duration) error {
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		if st, err = s.Query(); err != nil {
			return err
		}
		if st.State == svc.Stopped {
			return nil
		}
	}
	return errors.New("等了太久")
}

// copyExe puts the program in place. A copy that is still running (an open
// window) is moved aside first: Windows lets a running program be renamed,
// not replaced.
func copyExe(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".new"
	if err := copyFile(src, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err == nil {
		return nil
	}
	old := dst + ".old"
	os.Remove(old)
	if err := os.Rename(dst, old); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	deleteAtReboot(old)
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// migrate moves a not-installed copy's state (the Tailscale login, the
// passcode, settings, the notes on devices) to the service, so the
// computer keeps its name and nobody has to log in again. An installed
// copy that already has a login keeps its own.
func migrate(from, to string) error {
	if _, err := os.Stat(filepath.Join(to, "net", "tailscaled.state")); err == nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(from, "net", "tailscaled.state")); err != nil {
		return nil
	}
	for _, name := range []string{"net", "auth", "app", "config.json"} {
		if err := copyTree(filepath.Join(from, name), filepath.Join(to, name)); err != nil {
			return err
		}
	}
	// One copy of the keys only: the not-installed one must not come back
	// as the same device.
	os.RemoveAll(filepath.Join(from, "net"))
	os.RemoveAll(filepath.Join(from, "auth"))
	return nil
}

func copyTree(src, dst string) error {
	fi, err := os.Stat(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return copyFile(src, dst)
	}
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(t, 0o700)
		}
		return copyFile(p, t)
	})
}

// allowSAS lets the service press Ctrl+Alt+Del (Windows' SoftwareSASGeneration
// policy: 1 = services may). What was there before is kept to put back.
func allowSAS() {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, policyKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	old, _, err := k.GetIntegerValue("SoftwareSASGeneration")
	before := uint32(0xFFFFFFFF) // not set
	if err == nil {
		before = uint32(old)
	}
	if u, _, err := registry.CreateKey(registry.LOCAL_MACHINE, uninstKey, registry.QUERY_VALUE|registry.SET_VALUE); err == nil {
		if _, _, err := u.GetIntegerValue("SelfRCSASBefore"); err != nil {
			u.SetDWordValue("SelfRCSASBefore", before)
		}
		u.Close()
	}
	if before == 0xFFFFFFFF {
		before = 0
	}
	if before&1 == 0 {
		k.SetDWordValue("SoftwareSASGeneration", before|1)
	}
}

func restoreSAS() {
	u, err := registry.OpenKey(registry.LOCAL_MACHINE, uninstKey, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	before, _, err := u.GetIntegerValue("SelfRCSASBefore")
	u.Close()
	if err != nil {
		return
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, policyKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if before == 0xFFFFFFFF {
		k.DeleteValue("SoftwareSASGeneration")
	} else {
		k.SetDWordValue("SoftwareSASGeneration", uint32(before))
	}
}

func firewall(exe string) {
	netsh("advfirewall", "firewall", "delete", "rule", "name=SelfRC")
	netsh("advfirewall", "firewall", "add", "rule", "name=SelfRC", "dir=in", "action=allow",
		"program="+exe, "enable=yes", "profile=any")
}

func netsh(args ...string) {
	c := exec.Command("netsh", args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	c.Run()
}

func writeUninstallEntry(exe string) {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, uninstKey, registry.ALL_ACCESS)
	if err != nil {
		return
	}
	defer k.Close()
	q := windows.EscapeArg(exe)
	k.SetStringValue("DisplayName", "SelfRC")
	k.SetStringValue("DisplayVersion", Version)
	k.SetStringValue("Publisher", "SelfRC")
	k.SetStringValue("DisplayIcon", exe)
	k.SetStringValue("InstallLocation", filepath.Dir(exe))
	k.SetStringValue("UninstallString", q+" uninstall")
	k.SetStringValue("QuietUninstallString", q+" uninstall -quiet")
	k.SetStringValue("URLInfoAbout", homepage)
	k.SetDWordValue("NoModify", 1)
	k.SetDWordValue("NoRepair", 1)
	if fi, err := os.Stat(exe); err == nil {
		k.SetDWordValue("EstimatedSize", uint32(fi.Size()/1024))
	}
}

// removeLater deletes the program folder once nothing runs from it any
// more (this uninstaller, open windows): a hidden cmd tries every second
// for a while; after a restart at the latest it is gone.
func removeLater(dir string) {
	if os.RemoveAll(dir) == nil {
		return
	}
	q := `"` + dir + `"`
	c := exec.Command("cmd.exe")
	c.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
		CmdLine:       `cmd.exe /d /q /c for /l %i in (1,1,120) do @(rd /s /q ` + q + ` 2>nul & if not exist ` + q + ` (exit) else (ping -n 2 127.0.0.1 >nul))`,
	}
	c.Dir = os.TempDir()
	c.Start()
	deleteAtReboot(filepath.Join(dir, "SelfRC.exe"))
	deleteAtReboot(dir)
}

func deleteAtReboot(p string) {
	if u, err := windows.UTF16PtrFromString(p); err == nil {
		windows.MoveFileEx(u, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
	}
}
