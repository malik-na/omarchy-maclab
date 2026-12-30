package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
)

// The head of Omarchy's Apple Silicon limine.conf, as limine-update writes it.
const omarchyLimineConf = `default_entry: 2
interface_branding: Omarchy Bootloader
timeout: 3

/+Omarchy
comment: Omarchy
comment: machine-id=0123456789abcdef0123456789abcdef order-priority=50
  //linux-aurora
  comment: 7.1.12-2-11.6-sep-ARCH
  protocol: efi
  path: boot():/EFI/Linux/omarchy_linux-aurora.efi
`

func testLimine(t *testing.T) *limineLayout {
	t.Helper()
	dir := t.TempDir()
	// Tests must not open the controller host boot-partition locks.
	priorLocks := bootPartitionLocks
	bootPartitionLocks = []string{filepath.Join(dir, "boot-partition.lock"), filepath.Join(dir, "limine-global.lock")}
	t.Cleanup(func() { bootPartitionLocks = priorLocks })
	l := &limineLayout{Conf: filepath.Join(dir, "limine.conf"), Stage: filepath.Join(dir, "maclab")}
	if err := os.WriteFile(l.Conf, []byte(omarchyLimineConf), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(l.Stage, 0o755); err != nil {
		t.Fatal(err)
	}
	return l
}

func stageLimineEntry(t *testing.T, l *limineLayout, job string) {
	t.Helper()
	d := filepath.Join(l.Stage, job)
	os.MkdirAll(d, 0o755)
	if err := os.WriteFile(filepath.Join(d, limineEntry), []byte(l.entryText(job, "maclab "+job+": 7.1.12-lab")), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLimineEntries(t *testing.T) {
	l := testLimine(t)
	stageLimineEntry(t, l, "j1001-120000-abcd")
	if err := l.writeEntries(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(l.Conf)
	want := omarchyLimineConf + "\n" + limineBegin + "\n" +
		"/maclab-j1001-120000-abcd\n    comment: maclab j1001-120000-abcd: 7.1.12-lab\n    protocol: efi\n    path: boot():/maclab/j1001-120000-abcd/uki.efi\n" +
		limineEnd + "\n"
	if string(got) != want {
		t.Fatalf("limine.conf:\n%s\nwant:\n%s", got, want)
	}

	// Idempotent, and a second job lands in the same block.
	stageLimineEntry(t, l, "j1001-130000-ef01")
	l.writeEntries()
	l.writeEntries()
	got, _ = os.ReadFile(l.Conf)
	if n := strings.Count(string(got), limineBegin); n != 1 {
		t.Fatalf("%d maclab blocks", n)
	}
	if !strings.Contains(string(got), "\n/maclab-j1001-130000-ef01\n") || !strings.HasPrefix(string(got), omarchyLimineConf) {
		t.Fatalf("limine.conf:\n%s", got)
	}

	// Cleaning up every job leaves an empty block and Omarchy's menu as it was.
	os.RemoveAll(filepath.Join(l.Stage, "j1001-120000-abcd"))
	os.RemoveAll(filepath.Join(l.Stage, "j1001-130000-ef01"))
	l.writeEntries()
	got, _ = os.ReadFile(l.Conf)
	if want := omarchyLimineConf + "\n" + limineBegin + "\n" + limineEnd + "\n"; string(got) != want {
		t.Fatalf("limine.conf:\n%s", got)
	}
}

// limine-update rewrites the menu on a kernel update and may move or drop the
// block; the next writeEntries puts exactly one back at the end.
func TestLimineEntriesAfterRewrite(t *testing.T) {
	l := testLimine(t)
	stageLimineEntry(t, l, "j1")
	l.writeEntries()
	conf, _ := os.ReadFile(l.Conf)
	moved := strings.Replace(string(conf), "/+Omarchy", "/+Omarchy\n  //linux-aurora-fallback\n  protocol: efi\n  path: boot():/EFI/Linux/omarchy_linux-aurora-fallback.efi", 1)
	os.WriteFile(l.Conf, []byte(moved), 0o644)
	l.writeEntries()
	got, _ := os.ReadFile(l.Conf)
	if n := strings.Count(string(got), limineBegin); n != 1 || !strings.HasSuffix(string(got), limineEnd+"\n") {
		t.Fatalf("limine.conf:\n%s", got)
	}
	if !strings.Contains(string(got), "linux-aurora-fallback") {
		t.Fatal("lost limine-update's own entries")
	}
}

// limine-snapper-sync rewrites limine.conf hourly and on every snapshot, and
// may drop the lab's block between arming a Lab boot and the reboot. Arming
// again puts the block and the one-shot back, and fails, rather than leave
// the Mac to boot its default entry, when it can't.
func TestLimineRearmAfterSnapperSync(t *testing.T) {
	oldVars := efivarsDir
	t.Cleanup(func() { efivarsDir = oldVars })
	efivarsDir = t.TempDir()
	l := testLimine(t)
	const job = "j1001-120000-abcd"
	stageLimineEntry(t, l, job)
	os.WriteFile(filepath.Join(l.Stage, job, "uki.efi"), []byte("uki"), 0o644)
	if err := l.arm(entryPrefix + job); err != nil {
		t.Fatal(err)
	}

	// the sync writes Omarchy's menu back without the block, and the
	// one-shot is gone too
	os.WriteFile(l.Conf, []byte(omarchyLimineConf), 0o644)
	deleteEfivar("LoaderEntryOneShot", bliGUID)
	if err := l.arm(entryPrefix + job); err != nil {
		t.Fatal(err)
	}
	conf, _ := os.ReadFile(l.Conf)
	if !strings.Contains(string(conf), "\n/"+entryPrefix+job+"\n") || l.armed() != entryPrefix+job {
		t.Fatalf("re-arm left one-shot %q and limine.conf:\n%s", l.armed(), conf)
	}

	// armed already: arming again leaves the one-shot's NVRAM variable alone
	v := efivarPath("LoaderEntryOneShot", bliGUID)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(v, old, old)
	if err := l.arm(entryPrefix + job); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(v); err != nil || !st.ModTime().Equal(old) {
		t.Errorf("arming an armed entry wrote the one-shot again: %v", err)
	}

	// no one-shot can be set: arming fails
	os.WriteFile(l.Conf, []byte(omarchyLimineConf), 0o644)
	efivarsDir = filepath.Join(t.TempDir(), "gone")
	if err := l.arm(entryPrefix + job); err == nil {
		t.Fatal("arm without efivars succeeded")
	}
}

type testUBootVar struct {
	guid [16]byte
	name string
	data []byte
}

func buildTestUBootVarFile(vars ...testUBootVar) []byte {
	var body []byte
	for _, v := range vars {
		var entry bytes.Buffer
		var hdr [32]byte
		binary.LittleEndian.PutUint32(hdr[0:4], uint32(len(v.data)))
		binary.LittleEndian.PutUint32(hdr[4:8], efiVarNV|efiVarBS|efiVarRT)
		copy(hdr[16:32], v.guid[:])
		entry.Write(hdr[:])
		entry.Write(utf16z(v.name))
		entry.Write(v.data)
		for entry.Len()%8 != 0 {
			entry.WriteByte(0)
		}
		body = append(body, entry.Bytes()...)
	}
	total := 24 + len(body)
	var fileHdr [24]byte
	copy(fileHdr[8:16], []byte("UbEfiVa\x01"))
	binary.LittleEndian.PutUint32(fileHdr[16:20], uint32(total))
	return append(fileHdr[:], body...)
}

func TestLimineDisarmRetriesWhenVarFileStillHoldsOneShot(t *testing.T) {
	oldVars := efivarsDir
	t.Cleanup(func() { efivarsDir = oldVars })
	efivarsDir = t.TempDir()

	l := testLimine(t)
	l.VarFile = filepath.Join(t.TempDir(), "ubootefi.var")

	otherGUID := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	armedVarFile := buildTestUBootVarFile(
		testUBootVar{guid: otherGUID, name: "OtherVar", data: utf16z("hello")},
		testUBootVar{guid: bliGUIDBytes, name: "LoaderEntryOneShot", data: utf16z("maclab-j1")},
	)
	cleanVarFile := buildTestUBootVarFile(
		testUBootVar{guid: otherGUID, name: "OtherVar", data: utf16z("maclab-j1")},
	)

	if err := os.WriteFile(l.VarFile, armedVarFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeEfivar("LoaderEntryOneShot", bliGUID, efiVarNV|efiVarBS|efiVarRT, utf16z("maclab-j1")); err != nil {
		t.Fatal(err)
	}
	if err := writeEfivar("VarToFile", ubootVarGUID, efiVarBS|efiVarRT, cleanVarFile); err != nil {
		t.Fatal(err)
	}

	// Block writeSynced(l.VarFile, ...) using a directory at l.VarFile+".tmp"
	// so the write fails with EISDIR even when tests run as root.
	tmpBlocker := l.VarFile + ".tmp"
	if err := os.MkdirAll(filepath.Join(tmpBlocker, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}

	// First disarm deletes LoaderEntryOneShot from efivarfs, then fails to persist VarFile.
	if err := l.disarm(); err == nil {
		t.Fatal("first disarm succeeded despite blocked VarFile write")
	}
	if got := l.armed(); got != "" {
		t.Fatalf("armed() = %q after first disarm, want empty efivar", got)
	}
	if has, err := l.varFileHasOneShot(); err != nil || !has {
		t.Fatalf("varFileHasOneShot after failed persist = (%v, %v), want (true, nil)", has, err)
	}

	// Second disarm sees armed() == "" but must still notice LoaderEntryOneShot in VarFile and fail again.
	if err := l.disarm(); err == nil {
		t.Fatal("second disarm returned nil while VarFile still held LoaderEntryOneShot")
	}

	// Once the write blocker clears, retrying disarm succeeds and removes LoaderEntryOneShot from VarFile.
	if err := os.RemoveAll(tmpBlocker); err != nil {
		t.Fatal(err)
	}
	if err := l.disarm(); err != nil {
		t.Fatalf("retry disarm failed after write recovered: %v", err)
	}
	if has, err := l.varFileHasOneShot(); err != nil || has {
		t.Fatalf("varFileHasOneShot after retry disarm = (%v, %v), want (false, nil)", has, err)
	}

	// Once both efivar and VarFile are clean, disarm returns early without reading VarToFile.
	if err := deleteEfivar("VarToFile", ubootVarGUID); err != nil {
		t.Fatal(err)
	}
	if err := l.disarm(); err != nil {
		t.Fatalf("disarm after clean VarFile failed: %v", err)
	}

	// A corrupt VarFile is repaired from VarToFile when VarToFile is readable.
	if err := writeEfivar("VarToFile", ubootVarGUID, efiVarBS|efiVarRT, cleanVarFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.VarFile, []byte("not a valid ubootefi.var"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.disarm(); err != nil {
		t.Fatalf("disarm failed to repair corrupt VarFile when VarToFile was readable: %v", err)
	}
	if has, err := l.varFileHasOneShot(); err != nil || has {
		t.Fatalf("repaired VarFile varFileHasOneShot = (%v, %v), want (false, nil)", has, err)
	}

	// A corrupt VarFile returns an error when VarToFile is unreadable/missing.
	if err := deleteEfivar("VarToFile", ubootVarGUID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.VarFile, []byte("not a valid ubootefi.var"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.disarm(); err == nil {
		t.Fatal("disarm returned nil when VarFile was corrupt and VarToFile was missing")
	}

	// An unreadable VarFile (directory fails ReadFile even as root) returns an error without repairing.
	l.VarFile = t.TempDir()
	if err := l.disarm(); err == nil {
		t.Fatal("disarm returned nil when VarFile could not be read")
	}
}

func TestLimineArmVerifiesUBootVarFile(t *testing.T) {
	oldVars := efivarsDir
	t.Cleanup(func() { efivarsDir = oldVars })
	efivarsDir = t.TempDir()

	l := testLimine(t)
	l.VarFile = filepath.Join(t.TempDir(), "ubootefi.var")
	stageLimineEntry(t, l, "j1")
	if err := os.WriteFile(filepath.Join(l.Stage, "j1", "uki.efi"), []byte("uki"), 0o644); err != nil {
		t.Fatal(err)
	}

	otherGUID := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	armedVarFile := buildTestUBootVarFile(
		testUBootVar{guid: bliGUIDBytes, name: "LoaderEntryOneShot", data: utf16z("maclab-j1")},
	)
	wrongVarVarFile := buildTestUBootVarFile(
		testUBootVar{guid: bliGUIDBytes, name: "LoaderEntrySelected", data: utf16z("maclab-j1")},
		testUBootVar{guid: otherGUID, name: "LoaderEntryOneShot", data: utf16z("maclab-j1")},
	)

	// (a) VarToFile holding LoaderEntryOneShot = maclab-j1: arm() succeeds.
	if err := writeEfivar("VarToFile", ubootVarGUID, efiVarBS|efiVarRT, armedVarFile); err != nil {
		t.Fatal(err)
	}
	if err := l.arm("maclab-j1"); err != nil {
		t.Fatalf("arm(maclab-j1) with valid VarToFile failed: %v", err)
	}
	if has, err := l.varFileHasOneShotEntry("maclab-j1"); err != nil || !has {
		t.Fatalf("varFileHasOneShotEntry(maclab-j1) = (%v, %v), want (true, nil)", has, err)
	}

	// (b) Damaged VarFile while already armed in efivarfs: arm() does not return early and rewrites VarFile.
	if err := os.WriteFile(l.VarFile, []byte("corrupt var file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.arm("maclab-j1"); err != nil {
		t.Fatalf("arm(maclab-j1) with damaged VarFile while already armed failed: %v", err)
	}
	if has, err := l.varFileHasOneShotEntry("maclab-j1"); err != nil || !has {
		t.Fatalf("VarFile was not rewritten cleanly after arm: (%v, %v)", has, err)
	}

	// (c) Entry name only in another variable (or under a different GUID): arm() fails with !has message.
	if err := deleteEfivar("LoaderEntryOneShot", bliGUID); err != nil {
		t.Fatal(err)
	}
	if err := writeEfivar("VarToFile", ubootVarGUID, efiVarBS|efiVarRT, wrongVarVarFile); err != nil {
		t.Fatal(err)
	}
	err := l.arm("maclab-j1")
	if err == nil || !strings.Contains(err.Error(), "one-shot is not in") {
		t.Fatalf("arm(maclab-j1) with entry only in other variables err = %v, want 'one-shot is not in'", err)
	}

	// (d) Corrupt VarToFile payload (valid magic prefix so persist writes it, invalid length so readback fails):
	// arm() returns the wrapped parse error rather than dropping err.
	if err := deleteEfivar("LoaderEntryOneShot", bliGUID); err != nil {
		t.Fatal(err)
	}
	badLenVarFile := append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, []byte("UbEfiVa\x01")...)
	badLenVarFile = append(badLenVarFile, 0xff, 0xff, 0, 0, 0, 0, 0, 0) // length 65535 > file size 24
	if err := writeEfivar("VarToFile", ubootVarGUID, efiVarBS|efiVarRT, badLenVarFile); err != nil {
		t.Fatal(err)
	}
	err = l.arm("maclab-j1")
	if err == nil || !errors.Is(err, errUBootVarFileCorrupt) {
		t.Fatalf("arm(maclab-j1) with corrupt readback err = %v, want wrapped errUBootVarFileCorrupt", err)
	}
}

func TestSweepStageJobsRetriesLimineVarFileDisarmWhenEfivarEmpty(t *testing.T) {
	oldVars := efivarsDir
	t.Cleanup(func() { efivarsDir = oldVars })
	efivarsDir = t.TempDir()

	oldLocks := bootPartitionLocks
	t.Cleanup(func() { bootPartitionLocks = oldLocks })
	locks := t.TempDir()
	bootPartitionLocks = []string{filepath.Join(locks, "boot-partition.lock"), filepath.Join(locks, "limine-global.lock")}

	lim := testLimine(t)
	lim.VarFile = filepath.Join(t.TempDir(), "ubootefi.var")

	otherGUID := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	armedJ1 := buildTestUBootVarFile(
		testUBootVar{guid: bliGUIDBytes, name: "LoaderEntryOneShot", data: utf16z("maclab-j1")},
	)
	armedOtherWithJ1InSecondVar := buildTestUBootVarFile(
		testUBootVar{guid: bliGUIDBytes, name: "LoaderEntrySelected", data: utf16z("maclab-j1")},
		testUBootVar{guid: otherGUID, name: "LoaderEntryOneShot", data: utf16z("maclab-j1")},
		testUBootVar{guid: bliGUIDBytes, name: "LoaderEntryOneShot", data: utf16z("maclab-other")},
	)
	cleanVarFileWithJ1InOtherVar := buildTestUBootVarFile(
		testUBootVar{guid: bliGUIDBytes, name: "LoaderEntrySelected", data: utf16z("maclab-j1")},
	)

	if err := writeEfivar("VarToFile", ubootVarGUID, efiVarBS|efiVarRT, cleanVarFileWithJ1InOtherVar); err != nil {
		t.Fatal(err)
	}

	l := &Linux{
		WorkDir:  t.TempDir(),
		identity: func() (string, string, string) { return "b1", "7.2.11-kg", "root=UUID=abcd" },
	}

	// A second variable holding maclab-j1 (or LoaderEntryOneShot under a different GUID)
	// must NOT false-match maclab-j1 when bliGUID/LoaderEntryOneShot holds maclab-other.
	if err := os.WriteFile(lim.VarFile, armedOtherWithJ1InSecondVar, 0o644); err != nil {
		t.Fatal(err)
	}
	if has, err := lim.varFileHasOneShotEntry("maclab-j1"); err != nil || has {
		t.Fatalf("varFileHasOneShotEntry(maclab-j1) = (%v, %v), want (false, nil)", has, err)
	}
	if has, err := lim.varFileHasOneShotEntry("maclab-other"); err != nil || !has {
		t.Fatalf("varFileHasOneShotEntry(maclab-other) = (%v, %v), want (true, nil)", has, err)
	}
	changed, err := l.sweepStageJobsLocked(lim, lim.Stage, []string{"j1"}, "", "", false, false, "")
	if err != nil {
		t.Fatalf("sweepStageJobsLocked(j1) with maclab-other one-shot err = %v", err)
	}
	if changed {
		t.Fatal("sweepStageJobsLocked(j1) unexpectedly disarmed maclab-other because another variable held maclab-j1")
	}
	if has, err := lim.varFileHasOneShotEntry("maclab-other"); err != nil || !has {
		t.Fatalf("maclab-other one-shot lost after j1 sweep: (%v, %v)", has, err)
	}

	// Now put maclab-j1 in bliGUID/LoaderEntryOneShot.
	if err := os.WriteFile(lim.VarFile, armedJ1, 0o644); err != nil {
		t.Fatal(err)
	}

	// Targeted sweep of j2 must NOT disarm when VarFile holds LoaderEntryOneShot for maclab-j1.
	changed, err = l.sweepStageJobsLocked(lim, lim.Stage, []string{"j2"}, "", "", false, false, "")
	if err != nil {
		t.Fatalf("sweepStageJobsLocked(j2) err = %v", err)
	}
	if changed {
		t.Fatal("sweepStageJobsLocked(j2) unexpectedly marked changed for maclab-j1 VarFile")
	}
	if has, err := lim.varFileHasOneShotEntry("maclab-j1"); err != nil || !has {
		t.Fatalf("sweepStageJobsLocked(j2) disarmed maclab-j1's VarFile one-shot: (%v, %v)", has, err)
	}

	// Block VarFile persist; targeted sweep of j1 sees armed() == "" but must still
	// detect maclab-j1 in VarFile, retry disarm, and return the persist error.
	tmpBlocker := lim.VarFile + ".tmp"
	if err := os.MkdirAll(filepath.Join(tmpBlocker, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	changed, err = l.sweepStageJobsLocked(lim, lim.Stage, []string{"j1"}, "", "", false, false, "")
	if err == nil {
		t.Fatal("sweepStageJobsLocked(j1) returned nil despite blocked VarFile persist")
	}
	if !changed {
		t.Fatal("sweepStageJobsLocked(j1) did not mark changed when retrying VarFile disarm")
	}

	// Once the blocker clears, retrying targeted sweep of j1 clears LoaderEntryOneShot from VarFile.
	if err := os.RemoveAll(tmpBlocker); err != nil {
		t.Fatal(err)
	}
	changed, err = l.sweepStageJobsLocked(lim, lim.Stage, []string{"j1"}, "", "", false, false, "")
	if err != nil {
		t.Fatalf("retry sweepStageJobsLocked(j1) err = %v", err)
	}
	if !changed {
		t.Fatal("retry sweepStageJobsLocked(j1) did not mark changed")
	}
	if has, err := lim.varFileHasOneShot(); err != nil || has {
		t.Fatalf("VarFile still contains LoaderEntryOneShot after retry sweep: (%v, %v)", has, err)
	}

	// If efivarfs is armed for maclab-other while VarFile holds maclab-other, targeted sweep of j1 leaves it alone.
	if err := writeEfivar("LoaderEntryOneShot", bliGUID, efiVarNV|efiVarBS|efiVarRT, utf16z("maclab-other")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lim.VarFile, armedOtherWithJ1InSecondVar, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := l.sweepStageJobsLocked(lim, lim.Stage, []string{"j1"}, "", "", false, false, ""); err != nil {
		t.Fatalf("sweepStageJobsLocked(j1) with maclab-other armed: %v", err)
	}
	if got := lim.armed(); got != "maclab-other" {
		t.Fatalf("armed() = %q, want maclab-other preserved", got)
	}

	// Damaged VarFile + runtime efivar armed to another job: targeted sweep of j1 must NOT drop maclab-other or overwrite VarFile.
	if err := os.WriteFile(lim.VarFile, []byte("corrupt var file"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err = l.sweepStageJobsLocked(lim, lim.Stage, []string{"j1"}, "", "", false, false, "")
	if err != nil {
		t.Fatalf("sweepStageJobsLocked(j1) with corrupt VarFile and maclab-other armed err = %v", err)
	}
	if changed {
		t.Fatal("sweepStageJobsLocked(j1) unexpectedly touched corrupt VarFile while maclab-other was armed")
	}
	if got := lim.armed(); got != "maclab-other" {
		t.Fatalf("armed() = %q, want maclab-other preserved", got)
	}
	if data, _ := os.ReadFile(lim.VarFile); string(data) != "corrupt var file" {
		t.Fatalf("corrupt VarFile modified while maclab-other was armed: %q", data)
	}

	// Damaged VarFile + runtime efivar unreadable (directory fails readEfivar even as root,
	// so armed() returns ""): targeted sweep of j1 must return an error and NOT drop or overwrite either file.
	if err := deleteEfivar("LoaderEntryOneShot", bliGUID); err != nil {
		t.Fatal(err)
	}
	badEfivar := efivarPath("LoaderEntryOneShot", bliGUID)
	if err := os.MkdirAll(filepath.Join(badEfivar, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	changed, err = l.sweepStageJobsLocked(lim, lim.Stage, []string{"j1"}, "", "", false, false, "")
	if err == nil {
		t.Fatal("sweepStageJobsLocked(j1) returned nil when runtime efivar could not be read")
	}
	if changed {
		t.Fatal("sweepStageJobsLocked(j1) marked changed when runtime efivar could not be read")
	}
	if data, _ := os.ReadFile(lim.VarFile); string(data) != "corrupt var file" {
		t.Fatalf("corrupt VarFile overwritten despite unreadable runtime efivar: %q", data)
	}
	if err := os.RemoveAll(badEfivar); err != nil {
		t.Fatal(err)
	}

	// Damaged VarFile + runtime efivar confirmed absent (os.ErrNotExist): targeted sweep of j1 repairs VarFile.
	changed, err = l.sweepStageJobsLocked(lim, lim.Stage, []string{"j1"}, "", "", false, false, "")
	if err != nil {
		t.Fatalf("sweepStageJobsLocked(j1) failed to repair corrupt VarFile when efivar absent: %v", err)
	}
	if !changed {
		t.Fatal("sweepStageJobsLocked(j1) did not mark changed after repairing corrupt VarFile")
	}
	if has, err := lim.varFileHasOneShot(); err != nil || has {
		t.Fatalf("repaired VarFile varFileHasOneShot = (%v, %v), want (false, nil)", has, err)
	}
}

func TestParseRealUBootVarFileReadOnly(t *testing.T) {
	p := os.Getenv("MACLAB_REAL_UBOOT_VAR_FILE")
	if p == "" {
		t.Skip("MACLAB_REAL_UBOOT_VAR_FILE not set")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("reading %s: %v", p, err)
	}
	if len(b) < 24 {
		t.Fatalf("%s too short: %d bytes", p, len(b))
	}
	val, found, err := parseUBootVarFileOneShot(b)
	if err != nil {
		t.Fatalf("parseUBootVarFileOneShot(%s) (%d bytes, magic=%x): %v", p, len(b), b[8:16], err)
	}
	t.Logf("parsed real U-Boot VarFile %s: size=%d magic=%x total=%d found=%v val=%q",
		p, len(b), b[8:16], binary.LittleEndian.Uint32(b[16:20]), found, val)
}

func TestUTF16z(t *testing.T) {
	b := utf16z("maclab-j1")
	if len(b) != 2*len("maclab-j1")+2 || b[0] != 'm' || b[1] != 0 || b[len(b)-1] != 0 || b[len(b)-2] != 0 {
		t.Fatalf("% x", b)
	}
	if got := fromUTF16z(b); got != "maclab-j1" {
		t.Fatal(got)
	}
}

// Staging an installed entry checks the UKI's SHA256 and that the path's #pin
// is its BLAKE2b-512: on these Macs Limine only warns on a mismatch.
func TestStageInstalledChecksBlake2bPin(t *testing.T) {
	l := testLimine(t)
	esp := filepath.Dir(l.Conf)
	l.ESP = mount{Target: esp}
	os.MkdirAll(filepath.Join(esp, "EFI/Linux"), 0o755)
	os.WriteFile(filepath.Join(esp, "EFI/Linux/x.efi"), []byte("abc"), 0o644)
	sum := sha256.Sum256([]byte("abc"))
	// BLAKE2b-512("abc"), RFC 7693 appendix A
	const abc = "ba80a53f981c4d0d6a2797b69f12f6e94c212f14685ac4b74b12bb6fdbffa2d17d87c5392aab792dc252d5de4533cc9518d38aa8dbf1925ab92386edd4009923"
	if got, _ := fileBlake2b(filepath.Join(esp, "EFI/Linux/x.efi")); got != abc {
		t.Fatalf("fileBlake2b: %s", got)
	}
	locks := t.TempDir()
	bootPartitionLocks = []string{filepath.Join(locks, "boot-partition.lock"), filepath.Join(locks, "limine-global.lock")}
	stage := func(pin string) error {
		_, err := (&Linux{}).stageInstalled("j1", &api.InstalledStage{Path: "boot():/EFI/Linux/x.efi#" + pin, UKISHA256: hex.EncodeToString(sum[:]),
			Cmdline: "root=UUID=x rw maclab.job=j1 panic=10", Release: "12.0"}, l, t.TempDir())
		return err
	}
	if err := stage(strings.Repeat("0", 128)); err == nil || !strings.Contains(err.Error(), "pins") {
		t.Fatalf("a wrong pin: %v", err)
	}
	if err := stage(abc); err != nil {
		t.Fatalf("the right pin: %v", err)
	}
}

// limineEnrolledSum is what `limine enroll-config` wrote on the m1air for a
// limine.conf of "timeout: 3\n".
const limineEnrolledSum = "fc00642323e1400a27f8a4401f2fcb329824d37b25545eb1475900d097c3323405d5b1ddceb98dd34f042d9da87dece9b86870a6f4cf1326c73596c90940e788"

// limineBinary is a Limine EFI binary in miniature with sum in its checksum
// slot, or the 128 '0's it ships with for "".
func limineBinary(sum string) []byte {
	if sum == "" {
		sum = strings.Repeat("0", 128)
	}
	return []byte("MZ\x00limine.conf\x00" + limineChecksumSlot + sum + "\x00")
}

// `limine enroll-config` writes limine.conf's BLAKE2B after the signature in
// Limine's EFI binary, and --reset puts the 128 '0's back.
func TestLimineConfigEnrolled(t *testing.T) {
	zeros := strings.Repeat("0", 128)
	for _, c := range []struct {
		name     string
		bin      []byte
		enrolled bool
	}{
		{"as shipped", limineBinary(""), false},
		{"enrolled", limineBinary(limineEnrolledSum), true},
		{"no slot: not Limine, or too old to enroll", []byte("limine.conf\x00" + zeros), false},
		{"cut short", []byte(limineChecksumSlot + limineEnrolledSum[:64]), false},
		{"only the first slot counts", []byte(limineChecksumSlot + zeros + limineChecksumSlot + limineEnrolledSum), false},
	} {
		if got := limineConfigEnrolled(c.bin); got != c.enrolled {
			t.Errorf("%s: enrolled %v", c.name, got)
		}
	}
}

// Each case is what Limine's own load_key_value_config made of it on the
// m1air (limine-mkinitcpio-hook 1.39.0).
func TestLimineEnrollsConfig(t *testing.T) {
	for _, c := range []struct {
		defaults string
		on       bool
	}{
		{"", false},
		{"ENABLE_ENROLL_LIMINE_CONFIG=yes\n", true},
		{`ENABLE_ENROLL_LIMINE_CONFIG="yes"`, true},
		{"  ENABLE_ENROLL_LIMINE_CONFIG = \"yes\"\n", true},
		{"ENABLE_ENROLL_LIMINE_CONFIG=\tyes\n", true},
		{"ENABLE_ENROLL_LIMINE_CONFIG=\"yes\n", true},
		{"ENABLE_ENROLL_LIMINE_CONFIG=YES\n", false},
		{"ENABLE_ENROLL_LIMINE_CONFIG='yes'\n", false},
		{"ENABLE_ENROLL_LIMINE_CONFIG=yes # on\n", false},
		{"ENABLE_ENROLL_LIMINE_CONFIG=yes \n", false},
		{"ENABLE_ENROLL_LIMINE_CONFIG=yes\r\n", false},
		{"#ENABLE_ENROLL_LIMINE_CONFIG=yes\n", false},
		{"export ENABLE_ENROLL_LIMINE_CONFIG=yes\n", false},
		{"enable_enroll_limine_config=yes\n", false},
		{"ENABLE_ENROLL_LIMINE_CONFIG=yes\nENABLE_ENROLL_LIMINE_CONFIG=no\n", false},
		{"ENABLE_ENROLL_LIMINE_CONFIG=no\nENABLE_ENROLL_LIMINE_CONFIG=yes\n", true},
	} {
		p := filepath.Join(t.TempDir(), "limine")
		if err := os.WriteFile(p, []byte(c.defaults), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := limineEnrollsConfig(p); got != c.on {
			t.Errorf("%q: on %v", c.defaults, got)
		}
	}
	if limineEnrollsConfig(filepath.Join(t.TempDir(), "limine")) {
		t.Error("no /etc/default/limine: on")
	}
}
