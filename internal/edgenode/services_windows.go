package edgenode

import (
	"context"
	"encoding/binary"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// listening asks Windows which programs accept IPv4 connections. A program that
// listens on every address, IPv6 included, is in this table too.
func listening(context.Context) []Service {
	const listeners, row = 3, 24 // TCP_TABLE_OWNER_PID_LISTENER, MIB_TCPROW_OWNER_PID
	size := uint32(16 << 10)
	var table []byte
	for { // the table may grow between two calls
		table = make([]byte, size)
		result, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, listeners, 0)
		if result == 0 {
			break
		}
		if windows.Errno(result) != windows.ERROR_INSUFFICIENT_BUFFER {
			return nil
		}
	}
	system, _ := windows.GetSystemWindowsDirectory()
	var services []Service
	for i := range int(binary.LittleEndian.Uint32(table)) {
		entry := table[4+i*row:]
		host := netip.AddrFrom4([4]byte(entry[4:8]))
		port := int(binary.BigEndian.Uint16(entry[8:10]))
		pid := binary.LittleEndian.Uint32(entry[20:24])
		// High ports are picked at random and will be different next time.
		if port == 0 || port >= 49152 || !host.IsUnspecified() && host != netip.AddrFrom4([4]byte{127, 0, 0, 1}) ||
			pid == uint32(os.Getpid()) || slices.ContainsFunc(services, func(s Service) bool { return s.Port == port }) {
			continue
		}
		// Windows hides the path of its own services and of other people's programs.
		path := programPath(pid)
		if path == "" || inside(path, system) {
			continue
		}
		program := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe")
		services = append(services, Service{port, program, riskOf(program, strconv.Itoa(port)), installedApp(path, program)})
	}
	slices.SortFunc(services, func(a, b Service) int { return a.Port - b.Port })
	return services
}

func programPath(pid uint32) string {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(process)
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name))
	if windows.QueryFullProcessImageName(process, 0, &name[0], &size) != nil {
		return ""
	}
	return windows.UTF16ToString(name[:size])
}

func inside(path, folder string) bool {
	return folder != "" && strings.HasPrefix(strings.ToLower(path), strings.ToLower(strings.TrimSuffix(folder, `\`))+`\`)
}

// ownersPrograms are installed like apps but run what the owner started.
var ownersPrograms = strings.Fields("node deno bun python pythonw java javaw php ruby dotnet nginx httpd caddy hugo com.docker.backend wslrelay")

func installedApp(path, program string) bool {
	if slices.Contains(ownersPrograms, program) {
		return false
	}
	return slices.ContainsFunc([]string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramW6432"), filepath.Join(os.Getenv("LocalAppData"), "Programs")},
		func(folder string) bool { return inside(path, folder) })
}
