package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const ServiceName = "PoskillRMMAgent"

func installDir() string {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "PoskillRMM")
}

func InstallService() error {
	bin := filepath.Join(installDir(), "poskill-agent.exe")
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to service manager (run as Administrator): %w", err)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(ServiceName); err == nil {
		s.Control(svc.Stop)
		time.Sleep(2 * time.Second)
		s.Close()
	}
	if err := copySelf(bin); err != nil {
		return err
	}
	s, err := m.OpenService(ServiceName)
	if err != nil {
		s, err = m.CreateService(ServiceName, bin, mgr.Config{
			DisplayName:      "PoskillRMM Agent",
			Description:      "PoskillRMM remote monitoring and management agent",
			StartType:        mgr.StartAutomatic,
			ServiceStartName: "LocalSystem",
		}, "run")
		if err != nil {
			return err
		}
	}
	defer s.Close()
	s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 86400)
	return s.Start()
}

func Uninstall(purge bool) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(ServiceName); err == nil {
		s.Delete()
		s.Close()
	}
	dirs := `"` + installDir() + `"`
	if purge {
		dirs += ` "` + ConfigDir() + `"`
	}
	// delete files after we exit
	cmd := exec.Command("cmd.exe", "/c", "ping -n 4 127.0.0.1 >nul & sc stop "+ServiceName+" & ping -n 3 127.0.0.1 >nul & rmdir /s /q "+dirs)
	hideWindow(cmd)
	return cmd.Start()
}

// RunAsService runs the agent under the Windows Service Control Manager when applicable.
func RunAsService(run func(ctx context.Context)) bool {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false
	}
	svc.Run(ServiceName, &winSvc{run: run})
	return true
}

type winSvc struct{ run func(ctx context.Context) }

func (w *winSvc) Execute(args []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	s <- svc.Status{State: svc.StartPending}
	go w.run(ctx)
	s <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			s <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			cancel()
			s <- svc.Status{State: svc.StopPending}
			return false, 0
		}
	}
	return false, 0
}
