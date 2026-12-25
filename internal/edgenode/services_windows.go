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

// listener is one row of Windows' table of programs that accept connections.
type listener struct {
	host netip.Addr
	port int
	pid  uint32
}

func listeners(family uint32) []listener {
	const kind = 3 // TCP_TABLE_OWNER_PID_LISTENER
	size := uint32(16 << 10)
	var table []byte
	for { // the table may grow between two calls
		table = make([]byte, size)
		result, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(family), kind, 0)
		if result == 0 {
			break
		}
		if windows.Errno(result) != windows.ERROR_INSUFFICIENT_BUFFER {
			return nil
		}
	}
	var found []listener
	for i := range int(binary.LittleEndian.Uint32(table)) {
		if family == windows.AF_INET6 { // MIB_TCP6ROW_OWNER_PID
			row := table[4+i*56:]
			found = append(found, listener{netip.AddrFrom16([16]byte(row[:16])), int(binary.BigEndian.Uint16(row[20:22])), binary.LittleEndian.Uint32(row[52:56])})
		} else { // MIB_TCPROW_OWNER_PID
			row := table[4+i*24:]
			found = append(found, listener{netip.AddrFrom4([4]byte(row[4:8])), int(binary.BigEndian.Uint16(row[8:10])), binary.LittleEndian.Uint32(row[20:24])})
		}
	}
	return found
}

// listening asks Windows which programs accept connections. One that listens on
// every address, as Node does, is only in the table for IPv6.
func listening(context.Context) []Service {
	system, _ := windows.GetSystemWindowsDirectory()
	var services []Service
	for _, l := range append(listeners(windows.AF_INET), listeners(windows.AF_INET6)...) {
		// High ports are picked at random and will be different next time.
		if l.port == 0 || l.port >= 49152 || !l.host.IsUnspecified() && l.host != netip.AddrFrom4([4]byte{127, 0, 0, 1}) ||
			l.pid == uint32(os.Getpid()) || slices.ContainsFunc(services, func(s Service) bool { return s.Port == l.port }) {
			continue
		}
		// Windows hides the path of its own services and of other people's programs.
		path := programPath(l.pid)
		if path == "" || inside(path, system) {
			continue
		}
		program := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe")
		services = append(services, Service{l.port, program, riskOf(program, strconv.Itoa(l.port)), installedApp(path, program)})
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
