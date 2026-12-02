package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// waitPIDFile holds the PID of a `lab lend --and-test` process while `lab test`
// runs right after enrollment: lab-agent holds off checking in until that
// exact process exits, so the lab's automatic first baseline never reboots the
// Mac mid-test. Lives under /run so a reboot always clears it.
const (
	waitPIDFile = "/run/lab-agent/wait-for-test.json"
	waitPIDWarn = 2 * time.Hour
)

type waitPIDRecord struct {
	DeviceID  string    `json:"device_id,omitempty"`
	PID       int       `json:"pid"`
	StartTime string    `json:"start_time"`
	Expires   time.Time `json:"expires"`
}

func ensureRootDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a real directory", dir)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		return fmt.Errorf("%s is not owned by uid %d", dir, os.Geteuid())
	}
	return os.Chmod(dir, 0o700)
}

func withWaitPIDLock(path string, fn func() error) error {
	if err := ensureRootDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

func recordWaitPID(path, deviceID string, pid, uid int, now time.Time) error {
	if pid <= 0 {
		return errors.New("wait-pid must be positive")
	}
	if runtime.GOOS != "linux" {
		return nil
	}
	start, err := procStartTime(pid, uid)
	if err != nil {
		return fmt.Errorf("wait-pid %d: %w", pid, err)
	}
	rec := waitPIDRecord{DeviceID: deviceID, PID: pid, StartTime: start, Expires: now.Add(waitPIDWarn)}
	b, _ := json.Marshal(rec)
	return withWaitPIDLock(path, func() error {
		return writeAtomicSecret(path, append(b, '\n'))
	})
}

// clearOtherDeviceWaitPID removes path under the wait-pid lock ONLY when it is
// corrupt or belongs to a different DeviceID, preserving any live gate for the
// current enrollment during maintenance setup.
func clearOtherDeviceWaitPID(path, deviceID string) {
	if runtime.GOOS != "linux" {
		return
	}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return
	}
	_ = withWaitPIDLock(path, func() error {
		cur, valid, err := readWaitPIDFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				_ = os.Remove(path)
			}
			return nil
		}
		if !valid || (deviceID != "" && cur.DeviceID != deviceID) {
			_ = os.Remove(path)
		}
		return nil
	})
}

func readWaitPIDFile(path string) (waitPIDRecord, bool, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return waitPIDRecord{}, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
		return waitPIDRecord{}, false, errors.New("invalid wait-pid file")
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		return waitPIDRecord{}, false, errors.New("wait-pid file owned by another user")
	}
	b := make([]byte, st.Size())
	if _, err := f.Read(b); err != nil {
		return waitPIDRecord{}, false, err
	}
	var rec waitPIDRecord
	if json.Unmarshal(b, &rec) != nil || rec.PID <= 0 || rec.StartTime == "" {
		return waitPIDRecord{}, false, nil
	}
	return rec, true, nil
}

// removeWaitPIDIfMatch removes path under the wait-pid lock only if its
// current record still matches want (or is invalid when want == nil).
// Returns true when path is gone or removed, false if a newer valid gate
// replaced it (so the caller can reload and honor the replacement).
func removeWaitPIDIfMatch(path string, want *waitPIDRecord) bool {
	done := true
	_ = withWaitPIDLock(path, func() error {
		cur, valid, err := readWaitPIDFile(path)
		if err != nil {
			done = true
			return nil
		}
		if want == nil {
			if !valid {
				_ = os.Remove(path)
				done = true
			} else {
				done = false
			}
			return nil
		}
		if valid && cur.DeviceID == want.DeviceID && cur.PID == want.PID && cur.StartTime == want.StartTime {
			_ = os.Remove(path)
			done = true
			return nil
		}
		done = !valid
		return nil
	})
	return done
}

func writeAtomicSecret(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func waitForTestPID(ctx context.Context, path, deviceID string, clk Clock, logf func(string, ...any)) {
	for ctx.Err() == nil {
		rec, valid, err := readWaitPIDFile(path)
		if err != nil {
			return
		}
		if !valid {
			if removeWaitPIDIfMatch(path, nil) {
				return
			}
			continue
		}
		if rec.DeviceID != "" && deviceID != "" && rec.DeviceID != deviceID {
			return
		}
		if !procStillAlive(rec.PID, rec.StartTime) {
			if removeWaitPIDIfMatch(path, &rec) {
				return
			}
			continue
		}
		if logf != nil {
			logf("waiting for local lab test (pid %d) to finish before checking in", rec.PID)
		}
		warnedLong := false
		for ctx.Err() == nil {
			if !procStillAlive(rec.PID, rec.StartTime) {
				if removeWaitPIDIfMatch(path, &rec) {
					return
				}
				break
			}
			if !warnedLong && !rec.Expires.IsZero() && clk.Now().After(rec.Expires) {
				warnedLong = true
				if logf != nil {
					logf("local lab test (pid %d) is still running past %s; continuing to wait before checking in", rec.PID, waitPIDWarn)
				}
			}
			sleepCtx(ctx, clk, time.Second)
		}
	}
	// ctx was cancelled (e.g. lab-agent restart) while the test is still
	// running: preserve waitPIDFile so the restarted agent keeps holding off.
}

func procStillAlive(pid int, wantStart string) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	got, err := procStartTime(pid, -1)
	return err == nil && got == wantStart
}

// procStartTime reads field 22 (starttime) from /proc/<pid>/stat. When uid >= 0
// it also requires the process directory to be owned by uid.
func procStartTime(pid, uid int) (string, error) {
	dir := fmt.Sprintf("/proc/%d", pid)
	st, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if uid >= 0 {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != uid {
			return "", errors.New("process is owned by another user")
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return "", err
	}
	return parseProcStatStartTime(string(b))
}

// parseProcStatStartTime extracts field 22 (starttime) from a /proc/<pid>/stat
// line, safely skipping comm inside parentheses (which may contain spaces or
// parentheses).
func parseProcStatStartTime(line string) (string, error) {
	end := strings.LastIndexByte(line, ')')
	if end < 0 || end+2 >= len(line) {
		return "", errors.New("unexpected /proc/stat format")
	}
	// Fields after ") " start at field 3 (state); field 22 is index 19.
	fields := strings.Fields(line[end+2:])
	if len(fields) <= 19 {
		return "", errors.New("short /proc/stat line")
	}
	if _, err := strconv.ParseUint(fields[19], 10, 64); err != nil {
		return "", fmt.Errorf("invalid starttime %q", fields[19])
	}
	return fields[19], nil
}
