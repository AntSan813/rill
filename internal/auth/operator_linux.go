package auth

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type operatorListener struct {
	*net.UnixListener
	path string
	file os.FileInfo
}

func operatorDirectory(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("operator socket requires a clean absolute path")
	}
	root, err := os.Lstat("/")
	if err != nil {
		return err
	}
	rootOwner := root.Sys().(*syscall.Stat_t).Uid
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || stat.Uid != uint32(os.Geteuid()) && stat.Uid != rootOwner {
			return fmt.Errorf("unsafe operator socket directory ownership or type")
		}
		if dir == filepath.Dir(path) {
			if stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0022 != 0 {
				return fmt.Errorf("operator socket directory must be service-owned and not group/world writable")
			}
		} else {
			stickyRoot := stat.Uid == rootOwner && info.Mode()&os.ModeSticky != 0
			worldWritable := info.Mode().Perm()&0002 != 0
			foreignGroupWritable := info.Mode().Perm()&0020 != 0 && stat.Gid != uint32(os.Getegid())
			if !stickyRoot && (worldWritable || foreignGroupWritable) {
				return fmt.Errorf("unsafe operator socket ancestor permissions")
			}
		}
		if dir == "/" {
			return nil
		}
	}
}

func staleOperatorSocket(path string, gid int) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&os.ModeSocket == 0 || stat.Uid != uint32(os.Geteuid()) || stat.Gid != uint32(gid) || info.Mode().Perm()&0007 != 0 {
		return fmt.Errorf("unsafe existing operator socket")
	}
	conn, dialErr := net.DialTimeout("unix", path, 250*time.Millisecond)
	if dialErr == nil {
		conn.Close()
		return fmt.Errorf("operator socket is already active")
	}
	if !errors.Is(dialErr, syscall.ECONNREFUSED) {
		return fmt.Errorf("cannot establish that operator socket is stale: %w", dialErr)
	}
	return os.Remove(path)
}

func ListenOperator(path string, gid int) (net.Listener, error) {
	if gid < 0 {
		return nil, fmt.Errorf("invalid operator group")
	}
	if err := operatorDirectory(path); err != nil {
		return nil, err
	}
	// Serialize the stale check and publication, including two processes racing
	// for one configured path. Slot-specific paths still accept independently.
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err := unix.Flock(int(parent.Fd()), unix.LOCK_EX); err != nil {
		return nil, err
	}
	defer unix.Flock(int(parent.Fd()), unix.LOCK_UN)
	if err := staleOperatorSocket(path, gid); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(path), ".operator-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	directory, err := os.Open(stage)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	// Bind inside a private directory, then publish after chmod/chown. This
	// avoids a connect-before-chmod race even when the process umask is permissive.
	bindPath := "/proc/self/fd/" + strconv.Itoa(int(directory.Fd())) + "/socket"
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: bindPath, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	stagedPath := filepath.Join(stage, "socket")
	if err = os.Chown(stagedPath, os.Geteuid(), gid); err == nil {
		err = os.Chmod(stagedPath, 0660)
	}
	if err == nil {
		err = unix.Renameat2(unix.AT_FDCWD, stagedPath, unix.AT_FDCWD, path, unix.RENAME_NOREPLACE)
	}
	if err != nil {
		listener.Close()
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		listener.Close()
		return nil, err
	}
	return &operatorListener{UnixListener: listener, path: path, file: info}, nil
}

func (l *operatorListener) Accept() (net.Conn, error) {
	conn, err := l.AcceptUnix()
	if err != nil {
		return nil, err
	}
	raw, err := conn.SyscallConn()
	var credential *unix.Ucred
	if err == nil {
		var credentialErr error
		err = raw.Control(func(fd uintptr) {
			credential, credentialErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		})
		if err == nil {
			err = credentialErr
		}
	}
	if err != nil || credential == nil {
		conn.Close()
		return nil, fmt.Errorf("operator peer credentials unavailable: %w", err)
	}
	return &operatorConnection{Conn: conn, peer: OperatorPeer{UID: credential.Uid, GID: credential.Gid, PID: credential.Pid}}, nil
}

func (l *operatorListener) Close() error {
	// Share publication's lock through the inode check and unlink. Otherwise a
	// new listener could replace a stale socket between SameFile and Remove.
	parent, lockErr := os.Open(filepath.Dir(l.path))
	if lockErr != nil {
		return errors.Join(l.UnixListener.Close(), lockErr)
	}
	defer parent.Close()
	if lockErr = unix.Flock(int(parent.Fd()), unix.LOCK_EX); lockErr != nil {
		return errors.Join(l.UnixListener.Close(), lockErr)
	}
	defer unix.Flock(int(parent.Fd()), unix.LOCK_UN)
	err := l.UnixListener.Close()
	if info, statErr := os.Lstat(l.path); statErr == nil && os.SameFile(l.file, info) {
		if removeErr := os.Remove(l.path); err == nil {
			err = removeErr
		}
	}
	return err
}
