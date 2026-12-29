package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// One project per worker process. These handles live until worker exit,
// never enter the broker, and are not inheritable. Keep multiple instances
// ready for pipelines and concurrently running tools, with one idle waiter.
const nullInstances = 32

type nullInstance struct {
	pipe        windows.Handle
	connect     windows.Overlapped
	read, write windows.Overlapped
}

// Restrict both halves of the LPAC access check to this user and the
// disposable package. LOCAL also scopes the name to the AppContainer.
func nullSecurity() (*windows.SecurityAttributes, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	const tokenAppContainerSID = 31
	var data struct {
		sid *windows.SID
		buf [128]byte
	}
	var n uint32
	err = windows.GetTokenInformation(token, tokenAppContainerSID, (*byte)(unsafe.Pointer(&data)), uint32(unsafe.Sizeof(data)), &n)
	if err != nil {
		return nil, err
	}
	if data.sid == nil {
		return nil, fmt.Errorf("missing project AppContainer SID")
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + user.User.Sid.String() + ")(A;;GA;;;" + data.sid.String() + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func startNullPipe() error {
	sa, err := nullSecurity()
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	name := fmt.Sprintf(`\\.\pipe\LOCAL\ck-%x`, nonce)
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	pool := make([]nullInstance, nullInstances)
	events := make([]windows.Handle, len(pool))
	flags := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED | windows.FILE_FLAG_FIRST_PIPE_INSTANCE)
	for i := range pool {
		p := &pool[i]
		p.pipe, err = windows.CreateNamedPipe(path, flags, windows.PIPE_TYPE_MESSAGE|windows.PIPE_REJECT_REMOTE_CLIENTS, nullInstances, 4096, 8192, 0, sa)
		if err != nil {
			return fmt.Errorf("create null pipe %d: %w", i, err)
		}
		flags &^= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
		for _, op := range []*windows.Overlapped{&p.connect, &p.read, &p.write} {
			op.HEvent, err = windows.CreateEvent(nil, 1, 0, nil)
			if err != nil {
				return err
			}
		}
		events[i] = p.connect.HEvent
		if err = p.listen(); err != nil {
			return err
		}
	}
	go func() {
		for {
			i, err := windows.WaitForMultipleObjects(events, false, windows.INFINITE)
			if err != nil || i >= uint32(len(pool)) {
				fmt.Fprintf(os.Stderr, "wait for private stream (%d): %v\n", i, err)
				os.Exit(1)
			}
			p := &pool[i]
			if err := windows.ResetEvent(p.connect.HEvent); err != nil {
				fmt.Fprintln(os.Stderr, "reset private stream:", err)
				os.Exit(1)
			}
			go p.serve()
		}
	}()
	return os.Setenv("CHICKEN_NUL", name)
}

func (p *nullInstance) listen() error {
	p.connect = windows.Overlapped{HEvent: p.connect.HEvent}
	switch err := windows.ConnectNamedPipe(p.pipe, &p.connect); err {
	case nil, windows.ERROR_PIPE_CONNECTED, windows.ERROR_NO_DATA:
		return windows.SetEvent(p.connect.HEvent)
	case windows.ERROR_IO_PENDING:
		return nil
	default:
		return fmt.Errorf("listen for null stream: %w", err)
	}
}

func (p *nullInstance) serve() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Only one empty message at a time. Flush waits for consumption
		// or client close. A write-only client can still send output.
		for {
			var n uint32
			err := windows.WriteFile(p.pipe, nil, &n, &p.write)
			if err == windows.ERROR_IO_PENDING {
				err = windows.GetOverlappedResult(p.pipe, &p.write, &n, true)
			}
			if err != nil || windows.FlushFileBuffers(p.pipe) != nil {
				return
			}
		}
	}()
	var buf [8192]byte
	var pin runtime.Pinner
	pin.Pin(&buf)
	for {
		var n uint32
		err := windows.ReadFile(p.pipe, buf[:], &n, &p.read)
		if err == windows.ERROR_IO_PENDING {
			err = windows.GetOverlappedResult(p.pipe, &p.read, &n, true)
		}
		if err != nil {
			break
		}
	}
	pin.Unpin()
	windows.DisconnectNamedPipe(p.pipe)
	<-done
	if err := p.listen(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
