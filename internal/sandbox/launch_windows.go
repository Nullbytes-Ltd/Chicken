package sandbox

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unsafe"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"golang.org/x/sys/windows"
)

var profileDLL = windows.NewLazySystemDLL("userenv.dll")
var createProfile = profileDLL.NewProc("CreateAppContainerProfile")
var deleteProfile = profileDLL.NewProc("DeleteAppContainerProfile")
var inJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

func identity() (*windows.SID, string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, "", err
	}
	name := fmt.Sprintf("Chicken.Runner.%x", nonce)
	var sid *windows.SID
	label := windows.StringToUTF16Ptr(name)
	hr, _, _ := createProfile.Call(uintptr(unsafe.Pointer(label)), uintptr(unsafe.Pointer(label)), uintptr(unsafe.Pointer(label)), 0, 0, uintptr(unsafe.Pointer(&sid)))
	if hr != 0 || sid == nil {
		return nil, "", fmt.Errorf("create AppContainer: HRESULT %#x", hr)
	}
	return sid, name, nil
}

// Grant only the current user, SYSTEM and one random AppContainer access.
// The low integrity label permits writes only inside this disposable tree.
func scratch(sid *windows.SID, name string) (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	sddl := "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;0x1301bf;;;" + sid.String() + ")S:(ML;OICI;NW;;;LW)"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return "", err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	// TEMP can contain an 8.3 alias such as RUNNER~1. Resolve the parent
	// before dropping privileges. Cargo verifies unpack destinations by
	// canonical path, and the LPAC cannot enumerate profile ancestors.
	base, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", fmt.Errorf("resolve temporary directory: %w", err)
	}
	dir := filepath.Join(base, name)
	if err = windows.CreateDirectory(windows.StringToUTF16Ptr(dir), &sa); err != nil {
		return "", err
	}
	return dir, nil
}

func tokenValue(t windows.Token, kind uint32) (uint32, error) {
	var value, n uint32
	err := windows.GetTokenInformation(t, kind, (*byte)(unsafe.Pointer(&value)), 4, &n)
	return value, err
}

func checkChild(pi *windows.ProcessInformation, h windows.Handle) error {
	var member uint32
	if ok, _, err := inJob.Call(uintptr(pi.Process), uintptr(h), uintptr(unsafe.Pointer(&member))); ok == 0 {
		return err
	}
	if member == 0 {
		return errors.New("job assignment missing")
	}
	var t windows.Token
	if err := windows.OpenProcessToken(pi.Process, windows.TOKEN_QUERY, &t); err != nil {
		return err
	}
	defer t.Close()
	if v, err := tokenValue(t, 29); err != nil || v != 1 {
		return fmt.Errorf("missing AppContainer token (%v)", err)
	}
	// TokenCapabilities returns TOKEN_GROUPS. Fail closed even for an
	// unexpectedly large token. The worker also probes effective LPAC access.
	var groups struct {
		Count uint32
		Entry windows.SIDAndAttributes
		Extra [512]byte
	}
	var n uint32
	if err := windows.GetTokenInformation(t, 30, (*byte)(unsafe.Pointer(&groups)), uint32(unsafe.Sizeof(groups)), &n); err != nil || groups.Count != 1 || groups.Entry.Sid == nil || groups.Entry.Sid.String() != registryRead {
		return fmt.Errorf("unexpected token capabilities (%d, %v)", groups.Count, err)
	}
	return nil
}

// Only an ordinary AppContainer (ALL APPLICATION PACKAGES) and the owner
// have access. An LPAC process must receive ERROR_ACCESS_DENIED.
func canary(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;GR;;;S-1-15-2-1)")
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	file, err := windows.CreateFile(windows.StringToUTF16Ptr(filepath.Join(dir, ".ordinary-container")), windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	return windows.CloseHandle(file)
}

// Windows registryRead is needed for Winsock initialization by the Go
// runtime even for local file I/O. It grants no network capabilities.
const registryRead = "S-1-15-3-1024-1065365936-1281604716-3511738428-1654721687-432734479-3232135806-4053264122-3456934681"

// Start suspended, with no network capabilities. Job assignment is
// atomic with process creation. The job handle itself is never inherited.
func launch(exe, dir string, args, env []string, sid *windows.SID, h windows.Handle, pipes [3]*os.File) (windows.ProcessInformation, error) {
	var pi windows.ProcessInformation
	attrs, err := windows.NewProcThreadAttributeList(4)
	if err != nil {
		return pi, err
	}
	defer attrs.Delete()
	registry, err := windows.StringToSid(registryRead)
	if err != nil {
		return pi, err
	}
	caps := struct {
		SID             *windows.SID
		Capabilities    *windows.SIDAndAttributes
		Count, Reserved uint32
	}{SID: sid, Count: 1, Capabilities: &windows.SIDAndAttributes{Sid: registry, Attributes: windows.SE_GROUP_ENABLED}}
	optOut := uint32(1)
	var pass [3]windows.Handle
	for i, f := range pipes {
		pass[i] = windows.Handle(f.Fd())
		if err := windows.SetHandleInformation(pass[i], windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return pi, err
		}
	}
	for _, a := range []struct {
		id    uintptr
		value unsafe.Pointer
		size  uintptr
	}{
		{0x20009, unsafe.Pointer(&caps), unsafe.Sizeof(caps)},     // SECURITY_CAPABILITIES
		{0x2000f, unsafe.Pointer(&optOut), unsafe.Sizeof(optOut)}, // ALL_APPLICATION_PACKAGES_POLICY
		{0x2000d, unsafe.Pointer(&h), unsafe.Sizeof(h)},           // JOB_LIST
		{windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&pass[0]), unsafe.Sizeof(pass)},
	} {
		if err = attrs.Update(a.id, a.value, a.size); err != nil {
			return pi, fmt.Errorf("process attribute %#x: %w", a.id, err)
		}
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = pass[0], pass[1], pass[2]
	si.ProcThreadAttributeList = attrs.List()
	cmd, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return pi, err
	}
	sort.Strings(env)
	var block []uint16
	for _, s := range env {
		block = append(block, windows.StringToUTF16(s)...)
	}
	block = append(block, 0)
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED | windows.IDLE_PRIORITY_CLASS)
	err = windows.CreateProcess(windows.StringToUTF16Ptr(exe), cmd, nil, nil, true, flags, &block[0], windows.StringToUTF16Ptr(dir), &si.StartupInfo, &pi)
	runtime.KeepAlive(attrs)
	if err != nil {
		return pi, fmt.Errorf("LPAC CreateProcess: %w", err)
	}
	defer windows.CloseHandle(pi.Thread)
	if err = checkChild(&pi, h); err == nil {
		_, err = windows.ResumeThread(pi.Thread)
	}
	if err != nil {
		windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process)
	}
	return pi, err
}

func runProcess(ctx context.Context, h windows.Handle, sid *windows.SID, exe, dir string, args, env []string, input io.Reader, limit int) ([]byte, error) {
	var parent, child [3]*os.File
	for i := range child {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		defer w.Close()
		if i == 0 {
			child[i], parent[i] = r, w
		} else {
			child[i], parent[i] = w, r
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	pi, err := launch(exe, dir, args, env, sid, h, child)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(pi.Process)
	for _, f := range child {
		f.Close()
	}
	out, diag := capped{remaining: limit}, capped{remaining: job.MaxLog}
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		defer parent[0].Close()
		if input != nil {
			_, _ = io.Copy(parent[0], input)
		}
	}()
	for i, w := range []*capped{&out, &diag} {
		go func() { defer wg.Done(); _, _ = io.Copy(w, parent[i+1]) }()
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(cancelled)
		_ = windows.TerminateJobObject(h, 1)
	})
	_, err = windows.WaitForSingleObject(pi.Process, windows.INFINITE)
	if !stop() {
		<-cancelled
	} // Do not race reuse of the job handle.
	// End descendants before waiting for them to release inherited pipe ends.
	killErr := windows.TerminateJobObject(h, 1)
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if killErr != nil {
		return nil, killErr
	}
	var exit uint32
	if err = windows.GetExitCodeProcess(pi.Process, &exit); err != nil {
		return nil, err
	}
	if exit != 0 {
		return nil, fmt.Errorf("Windows sandbox exit %#x: %s", exit, strings.TrimSpace(diag.buf.String()))
	}
	if out.overflow {
		return nil, errors.New("oversize artifact")
	}
	return out.buf.Bytes(), nil
}
