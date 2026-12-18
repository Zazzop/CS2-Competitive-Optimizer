//go:build windows

package winsvc

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

type scm struct{}

const (
	scManagerConnect         = 0x0001
	scManagerEnumerate       = 0x0004
	serviceQueryConfig       = 0x0001
	serviceChangeConfig      = 0x0002
	serviceQueryStatus       = 0x0004
	serviceConfigTriggerInfo = 8
)

func stateName(s uint32) string {
	switch s {
	case windows.SERVICE_STOPPED:
		return "stopped"
	case windows.SERVICE_START_PENDING:
		return "start-pending"
	case windows.SERVICE_STOP_PENDING:
		return "stop-pending"
	case windows.SERVICE_RUNNING:
		return "running"
	case windows.SERVICE_CONTINUE_PENDING:
		return "continue-pending"
	case windows.SERVICE_PAUSE_PENDING:
		return "pause-pending"
	case windows.SERVICE_PAUSED:
		return "paused"
	}
	return "unknown"
}

func startName(t uint32, delayed bool) string {
	switch t {
	case windows.SERVICE_BOOT_START:
		return StartBoot
	case windows.SERVICE_SYSTEM_START:
		return StartSystem
	case windows.SERVICE_AUTO_START:
		if delayed {
			return StartDelayed
		}
		return StartAuto
	case windows.SERVICE_DEMAND_START:
		return StartManual
	case windows.SERVICE_DISABLED:
		return StartDisabled
	}
	return "unknown"
}

func (scm) List() ([]Service, error) {
	h, err := windows.OpenSCManager(nil, nil, scManagerConnect|scManagerEnumerate)
	if err != nil {
		return nil, fmt.Errorf("open service control manager: %w", err)
	}
	defer windows.CloseServiceHandle(h)
	raw, err := enum(h, windows.SERVICE_WIN32|typeUserService|typeUserInstance)
	if err != nil {
		raw, err = enum(h, windows.SERVICE_WIN32)
		if err != nil {
			return nil, err
		}
	}
	out := make([]Service, 0, len(raw))
	for _, r := range raw {
		s := Service{Name: r.name, DisplayName: r.display, State: stateName(r.state), Type: r.typ, Start: "unknown"}
		if sh, err := windows.OpenService(h, windows.StringToUTF16Ptr(r.name), serviceQueryConfig|serviceQueryStatus); err == nil {
			queryConfig(sh, &s)
			windows.CloseServiceHandle(sh)
		}
		s.Classify()
		out = append(out, s)
	}
	FillDependents(out)
	return out, nil
}

type rawSvc struct {
	name, display string
	state, typ    uint32
}

func enum(h windows.Handle, typ uint32) ([]rawSvc, error) {
	var needed, count, resume uint32
	buf := make([]byte, 64*1024)
	var out []rawSvc
	for {
		err := windows.EnumServicesStatusEx(h, windows.SC_ENUM_PROCESS_INFO, typ, windows.SERVICE_STATE_ALL,
			&buf[0], uint32(len(buf)), &needed, &count, &resume, nil)
		if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
			return nil, err
		}
		items := unsafe.Slice((*windows.ENUM_SERVICE_STATUS_PROCESS)(unsafe.Pointer(&buf[0])), count)
		for _, it := range items {
			out = append(out, rawSvc{
				name:    windows.UTF16PtrToString(it.ServiceName),
				display: windows.UTF16PtrToString(it.DisplayName),
				state:   it.ServiceStatusProcess.CurrentState,
				typ:     it.ServiceStatusProcess.ServiceType,
			})
		}
		if err == nil {
			return out, nil
		}
		if needed > uint32(len(buf)) {
			buf = make([]byte, needed)
		}
	}
}

func queryConfig(sh windows.Handle, s *Service) {
	var needed uint32
	buf := make([]byte, 8192)
	for i := 0; i < 2; i++ {
		err := windows.QueryServiceConfig(sh, (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0])), uint32(len(buf)), &needed)
		if errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			buf = make([]byte, needed)
			continue
		}
		if err != nil {
			return
		}
		qc := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
		s.ImagePath = windows.UTF16PtrToString(qc.BinaryPathName)
		s.Dependencies = multiSZ(qc.Dependencies)
		delayed := false
		if qc.StartType == windows.SERVICE_AUTO_START {
			var d windows.SERVICE_DELAYED_AUTO_START_INFO
			if windows.QueryServiceConfig2(sh, windows.SERVICE_CONFIG_DELAYED_AUTO_START_INFO,
				(*byte)(unsafe.Pointer(&d)), uint32(unsafe.Sizeof(d)), &needed) == nil {
				delayed = d.IsDelayedAutoStartUp != 0
			}
		}
		s.Start = startName(qc.StartType, delayed)
		tb := make([]byte, 4096)
		if windows.QueryServiceConfig2(sh, serviceConfigTriggerInfo, &tb[0], uint32(len(tb)), &needed) == nil {
			s.Trigger = *(*uint32)(unsafe.Pointer(&tb[0])) > 0
		}
		return
	}
}

func multiSZ(p *uint16) []string {
	if p == nil {
		return nil
	}
	var out []string
	for {
		s := windows.UTF16PtrToString(p)
		if s == "" {
			return out
		}
		out = append(out, s)
		p = (*uint16)(unsafe.Add(unsafe.Pointer(p), (len(windows.StringToUTF16(s)))*2))
	}
}

func (scm) SetStart(name, start string) error {
	if !Valid(start) {
		return fmt.Errorf("invalid start type %q", start)
	}
	h, err := windows.OpenSCManager(nil, nil, scManagerConnect)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(h)
	sh, err := windows.OpenService(h, windows.StringToUTF16Ptr(name), serviceChangeConfig|serviceQueryConfig)
	if err != nil {
		return fmt.Errorf("open service %s: %w", name, err)
	}
	defer windows.CloseServiceHandle(sh)
	var t uint32
	switch start {
	case StartAuto, StartDelayed:
		t = windows.SERVICE_AUTO_START
	case StartManual:
		t = windows.SERVICE_DEMAND_START
	case StartDisabled:
		t = windows.SERVICE_DISABLED
	}
	if err := windows.ChangeServiceConfig(sh, windows.SERVICE_NO_CHANGE, t, windows.SERVICE_NO_CHANGE,
		nil, nil, nil, nil, nil, nil, nil); err != nil {
		return fmt.Errorf("change start type of %s: %w", name, err)
	}
	if t == windows.SERVICE_AUTO_START {
		d := windows.SERVICE_DELAYED_AUTO_START_INFO{}
		if start == StartDelayed {
			d.IsDelayedAutoStartUp = 1
		}
		if err := windows.ChangeServiceConfig2(sh, windows.SERVICE_CONFIG_DELAYED_AUTO_START_INFO, (*byte)(unsafe.Pointer(&d))); err != nil {
			return fmt.Errorf("set delayed start of %s: %w", name, err)
		}
	}
	return nil
}
