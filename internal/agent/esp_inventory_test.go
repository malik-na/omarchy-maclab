package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// m3MaxMenu is the shape of a Volunteer's M3 Max limine.conf whose ESP was
// full: an Omarchy directory holding three test kernels and the distro's own,
// a numeric default_entry and one more test kernel at the top.
const m3MaxMenu = `timeout: 5
remember_last_entry: yes
default_entry: 3

/+Omarchy
  //linux-aurora (secure-os base2 15b1e2e verbose)
  protocol: efi
  path: boot():/EFI/Linux/secureos_base2v.efi
  //linux-aurora (secure-os head2 9c50d3c verbose)
  protocol: efi
  path: boot():/EFI/Linux/secureos_head2v.efi
  //linux-aurora (secure-os head2 9c50d3c7ccc4)
  protocol: efi
  path: boot():/EFI/Linux/secureos_head2.efi
  //linux-aurora
  comment: 7.3.0-1-1-ARCH
  protocol: efi
  path: boot():/EFI/Linux/omarchy_linux-aurora.efi#9e60dfc0f967e031
/AVDTest
  protocol: efi
  path: boot():/EFI/Linux/avdtest.efi
`

// espWithUKIs makes an ESP holding a UKI of each kernel at EFI/Linux/<name>,
// padded to size bytes.
func espWithUKIs(t *testing.T, ukis map[string]string, size int) string {
	t.Helper()
	esp := t.TempDir()
	dir := filepath.Join(esp, "EFI", "Linux")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, kernel := range ukis {
		b := miniDefaultUKI(t, kernel, "root=x", []byte("Image"))
		b = append(b, make([]byte, size-len(b))...)
		if kernel == "" {
			b = make([]byte, size) // not a PE: its kernel can't be read
		}
		dst := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return esp
}

func TestParseLimineMenu(t *testing.T) {
	entries, def, hasConditional, ambiguousDefault, hasSpecialTitle := parseLimineMenu([]byte(m3MaxMenu))
	if def != "3" || hasConditional || ambiguousDefault || hasSpecialTitle {
		t.Fatalf("default_entry = %q, hasConditional = %v, ambiguousDefault = %v, hasSpecialTitle = %v", def, hasConditional, ambiguousDefault, hasSpecialTitle)
	}
	want := []limineMenuEntry{
		{"/Omarchy", "Omarchy", "", true, true},
		{"/Omarchy/linux-aurora (secure-os base2 15b1e2e verbose)", "Omarchy.linux-aurora--secure-os-base2-15b1e2e-verbose-", "EFI/Linux/secureos_base2v.efi", false, false},
		{"/Omarchy/linux-aurora (secure-os head2 9c50d3c verbose)", "Omarchy.linux-aurora--secure-os-head2-9c50d3c-verbose-", "EFI/Linux/secureos_head2v.efi", false, false},
		{"/Omarchy/linux-aurora (secure-os head2 9c50d3c7ccc4)", "Omarchy.linux-aurora--secure-os-head2-9c50d3c7ccc4-", "EFI/Linux/secureos_head2.efi", false, false},
		{"/Omarchy/linux-aurora", "Omarchy.linux-aurora", "EFI/Linux/omarchy_linux-aurora.efi", false, false},
		{"/AVDTest", "AVDTest", "EFI/Linux/avdtest.efi", false, false},
	}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("entries:\n got %+v\nwant %+v", entries, want)
	}
	for _, c := range []struct {
		res, want string
	}{
		{"boot():/EFI/Linux/a.efi", "EFI/Linux/a.efi"},
		{"boot():/EFI/Linux/a.efi#abc", "EFI/Linux/a.efi"},
		{"boot():/../EFI/Linux/a.efi", "EFI/Linux/a.efi"},
		{"boot(2):/EFI/Linux/a.efi", ""}, // another volume
		{"uuid(1234):/a.efi", ""},
	} {
		if got := espResource(c.res); got != c.want {
			t.Errorf("espResource(%q) = %q, want %q", c.res, got, c.want)
		}
	}
}

func TestDefaultEntries(t *testing.T) {
	entries, _, _, _, _ := parseLimineMenu([]byte(m3MaxMenu))
	for _, c := range []struct {
		def  string
		want []int
		ok   bool
	}{
		{"3", []int{2, 3}, true}, // directories counted, and not counted
		{"1", []int{0, 1}, true},
		{"", []int{0, 1}, true}, // unset is 1
		{"6", []int{5}, true},   // only with directories counted
		{"9", nil, false},
		{"AVDTest", []int{5}, true},
		{"/Omarchy/linux-aurora", []int{4}, true},
		{"Omarchy/linux-aurora", []int{4}, true},
		{"Omarchy.linux-aurora", []int{4}, true},
		{"nothing", nil, false},
	} {
		got, ok := defaultEntries(entries, c.def)
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("default_entry %q: %v, %v; want %v, %v", c.def, got, ok, c.want, c.ok)
		}
	}
}

func TestESPInventoryNamesOnlyWhatTheMacDoesntNeed(t *testing.T) {
	const size = 61 << 20
	esp := espWithUKIs(t, map[string]string{
		"omarchy_linux-aurora.efi": "7.3.0-1-1-ARCH",
		"secureos_base2v.efi":      "7.3.0-base2-ARCH+",
		"secureos_head2v.efi":      "7.3.0-ARCH+",
		"secureos_head2.efi":       "7.3.0-ARCH+",
		"avdtest.efi":              "7.3.0-avdtest+",
		"stray.efi":                "7.2.11-14-1-ARCH",
	}, size)
	c := espContext{Running: "7.3.0-1-1-ARCH", KnownGood: "7.2.11-14-1-ARCH", Selected: "Omarchy.linux-aurora", Menu: []byte(m3MaxMenu)}
	ukis, ok, numeric := espInventory(esp, 4096, c)
	if !ok || !numeric || len(ukis) != 6 {
		t.Fatalf("ok %v, numeric %v, %d UKIs: %+v", ok, numeric, len(ukis), ukis)
	}
	keep := map[string][]string{}
	for _, u := range ukis {
		keep[filepath.Base(u.Name)] = u.Keep
	}
	for name, want := range map[string][]string{
		"omarchy_linux-aurora.efi": {"running", "booted last"},
		"secureos_head2v.efi":      {"the default entry"},
		"secureos_head2.efi":       {"the default entry"},
		"stray.efi":                {"the Known-good kernel"},
		"secureos_base2v.efi":      nil,
		"avdtest.efi":              nil,
	} {
		if !reflect.DeepEqual(keep[name], want) {
			t.Errorf("%s kept for %v, want %v", name, keep[name], want)
		}
	}

	need := uint64(69 << 20)
	text := espInventoryText(esp, ukis, ok, numeric, 22<<20, need)
	for _, want := range []string{
		". " + filepath.Join(esp, "EFI", "Linux") + " holds:",
		"omarchy_linux-aurora.efi (61.0 MiB, kernel 7.3.0-1-1-ARCH, running, booted last, menu entry /Omarchy/linux-aurora)",
		"stray.efi (61.0 MiB, kernel 7.2.11-14-1-ARCH, the Known-good kernel, in no menu entry)",
		"the default entry or the Known-good kernel: avdtest.efi, secureos_base2v.efi;",
		"would free 122.0 MiB, enough to stage a test kernel.",
		"lab-agent removes none of them.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text doesn't say %q:\n%s", want, text)
		}
	}
	if short := espInventoryText(esp, ukis, ok, numeric, 0, 200<<20); !strings.Contains(short, "still 78.0 MiB short") {
		t.Errorf("not enough even then: %s", short)
	}
}

func TestESPInventoryKeepsEverythingWhenUnsure(t *testing.T) {
	esp := espWithUKIs(t, map[string]string{"a.efi": "6.1-a", "b.efi": "6.1-b", "c.efi": ""}, 8192)
	menu := "default_entry: 7\n/A\n  path: boot():/EFI/Linux/a.efi\n/B\n  path: boot():/EFI/Linux/b.efi\n"

	// A default_entry that names no entry: nothing is named unneeded.
	ukis, ok, numeric := espInventory(esp, 512, espContext{Running: "6.1-a", Menu: []byte(menu)})
	if ok {
		t.Fatal("default_entry 7 of 2 entries was told")
	}
	if text := espInventoryText(esp, ukis, ok, numeric, 0, 1<<20); !strings.Contains(text, "names none of them as unneeded") || strings.Contains(text, "would free") {
		t.Errorf("unsure, yet: %s", text)
	}

	// No menu read: the same.
	if _, ok, _ := espInventory(esp, 512, espContext{Running: "6.1-a"}); ok {
		t.Error("no limine.conf, yet the default was told")
	}

	// A UKI whose kernel can't be read is kept.
	ukis, _, _ = espInventory(esp, 512, espContext{Running: "6.1-a", Menu: []byte("default_entry: 1\n" + menu[len("default_entry: 7\n"):])})
	for _, u := range ukis {
		if filepath.Base(u.Name) == "c.efi" && !reflect.DeepEqual(u.Keep, []string{"its kernel can't be read"}) {
			t.Errorf("c.efi kept for %v", u.Keep)
		}
		if filepath.Base(u.Name) == "b.efi" && len(u.Keep) != 0 {
			t.Errorf("b.efi kept for %v", u.Keep)
		}
	}

	// No UKIs: nothing to say.
	if text := espInventoryText(t.TempDir(), nil, true, false, 0, 1); text != "" {
		t.Errorf("no UKIs: %q", text)
	}
}

func TestNumericDefaultIsUnsureWithACollapsedDirectory(t *testing.T) {
	menu := "default_entry: 3\n/Archive\n  //old1\n  path: boot():/EFI/Linux/a.efi\n  //old2\n  path: boot():/EFI/Linux/b.efi\n  //old3\n  path: boot():/EFI/Linux/c.efi\n" +
		"/+Omarchy\n  //Stable\n  path: boot():/EFI/Linux/stable.efi\n/Test\n  path: boot():/EFI/Linux/test.efi\n"
	entries, def, _, _, _ := parseLimineMenu([]byte(menu))
	if idx, ok := defaultEntries(entries, def); ok || idx != nil {
		t.Fatalf("numeric default with /Archive collapsed: %v, %v", idx, ok)
	}
	if _, ok := defaultEntries(entries, "Stable"); !ok {
		t.Error("a named default doesn't depend on the collapsed directory")
	}

	esp := espWithUKIs(t, map[string]string{"a.efi": "6.1-a", "b.efi": "6.1-b", "c.efi": "6.1-c", "stable.efi": "6.1-s", "test.efi": "6.1-t"}, 8192)
	ukis, ok, numeric := espInventory(esp, 512, espContext{Running: "6.1-t", KnownGood: "6.1-t", Menu: []byte(menu)})
	if ok {
		t.Fatal("inventory sure with a numeric default and a collapsed directory")
	}
	text := espInventoryText(esp, ukis, ok, numeric, 0, 1<<20)
	if strings.Contains(text, "would free") || !strings.Contains(text, "names none of them as unneeded") {
		t.Errorf("names something unneeded: %s", text)
	}

	open := strings.Replace(menu, "/Archive", "/+Archive", 1)
	if _, ok, _ := espInventory(esp, 512, espContext{Running: "6.1-t", Menu: []byte(open)}); !ok {
		t.Error("every directory open: the number can be placed")
	}
}

func TestRemovalAdviceWarnsAboutNumericDefault(t *testing.T) {
	esp := espWithUKIs(t, map[string]string{"a.efi": "6.1-a", "b.efi": "6.1-b", "c.efi": "6.1-c"}, 8192)
	menu := "default_entry: 3\n/A\n  path: boot():/EFI/Linux/a.efi\n/B\n  path: boot():/EFI/Linux/b.efi\n/C\n  path: boot():/EFI/Linux/c.efi\n"
	ukis, ok, numeric := espInventory(esp, 512, espContext{Running: "6.1-b", KnownGood: "6.1-b", Menu: []byte(menu)})
	if !ok || !numeric {
		t.Fatalf("flat menu: default_entry 3 ok=%v numeric=%v", ok, numeric)
	}
	text := espInventoryText(esp, ukis, ok, numeric, 0, 1<<20)
	for _, want := range []string{"would free", "numeric default_entry", "same target"} {
		if !strings.Contains(text, want) {
			t.Errorf("advice doesn't say %q:\n%s", want, text)
		}
	}

	namedMenu := strings.Replace(menu, "default_entry: 3", "default_entry: C", 1)
	ukis, ok, numeric = espInventory(esp, 512, espContext{Running: "6.1-b", KnownGood: "6.1-b", Menu: []byte(namedMenu)})
	if !ok || numeric {
		t.Fatalf("named default: ok=%v numeric=%v", ok, numeric)
	}
	if text := espInventoryText(esp, ukis, ok, numeric, 0, 1<<20); strings.Contains(text, "numeric default_entry") {
		t.Errorf("named default still warned about numeric default_entry:\n%s", text)
	}
}

func TestInventoryUnsureWhenDefaultImageIsOnAVolumeItCantResolve(t *testing.T) {
	esp := espWithUKIs(t, map[string]string{"stable.efi": "6.1-s", "test.efi": "6.1-t"}, 8192)
	for _, path := range []string{
		"uuid(1234-ABCD):/EFI/Linux/stable.efi",
		"guid(11111111-2222-3333-4444-555555555555):/EFI/Linux/stable.efi",
		"boot(2):/EFI/Linux/stable.efi",
	} {
		menu := "default_entry: 1\n/Stable\n  path: " + path + "\n/Test\n  path: boot():/EFI/Linux/test.efi\n"
		ukis, ok, numeric := espInventory(esp, 512, espContext{Running: "6.1-t", KnownGood: "6.1-t", Menu: []byte(menu)})
		if ok {
			t.Errorf("%s: default image can't be placed, yet the inventory was sure", path)
		}
		if text := espInventoryText(esp, ukis, ok, numeric, 0, 1<<20); strings.Contains(text, "would free") {
			t.Errorf("%s: names the default image unneeded: %s", path, text)
		}
	}
}

func TestInventoryHandlesRelativeNamedDefaultAndDirectoryOnlyDefault(t *testing.T) {
	esp := espWithUKIs(t, map[string]string{
		"omarchy_linux-aurora.efi": "7.3.0-1-1-ARCH",
		"old/extra.efi":            "7.2.0-old",
	}, 8192)
	menu := "default_entry: Omarchy/linux-aurora\n/+Omarchy\n  //linux-aurora\n  path: boot():/EFI/Linux/omarchy_linux-aurora.efi\n/Old\n  path: boot():/EFI/Linux/old/extra.efi\n"
	ukis, ok, numeric := espInventory(esp, 512, espContext{Running: "7.3.0-1-1-ARCH", Menu: []byte(menu)})
	if !ok || numeric {
		t.Fatalf("relative named default: ok=%v numeric=%v", ok, numeric)
	}
	text := espInventoryText(esp, ukis, ok, numeric, 0, 1<<20)
	if !strings.Contains(text, "old/extra.efi") || !strings.Contains(text, "would free") {
		t.Errorf("expected subdirectory UKI old/extra.efi as spare:\n%s", text)
	}
	if strings.Contains(text, "numeric default_entry") {
		t.Errorf("named default should not include numeric warning:\n%s", text)
	}

	// Directory-only defaults (named directory, or numeric landing only on a
	// directory with fewer leaves than n) protect no bootable UKI, so withhold
	// removal advice.
	for _, tc := range []struct {
		name string
		menu string
	}{
		{"named directory", "default_entry: Omarchy\n/+Omarchy\n  //linux-aurora\n  path: boot():/EFI/Linux/omarchy_linux-aurora.efi\n/Old\n  path: boot():/EFI/Linux/old/extra.efi\n"},
		{"named directory with colliding nested leaf", "default_entry: Omarchy\n/+Omarchy\n  //linux-aurora\n  path: boot():/EFI/Linux/omarchy_linux-aurora.efi\n/+Other\n  //Omarchy\n  path: boot():/EFI/Linux/old/extra.efi\n"},
		{"numeric hitting only a directory", "default_entry: 2\n/+A\n  //+B\n    ///linux-aurora\n    path: boot():/EFI/Linux/omarchy_linux-aurora.efi\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ukis, ok, numeric := espInventory(esp, 512, espContext{Running: "7.3.0-1-1-ARCH", Menu: []byte(tc.menu)})
			if ok {
				t.Fatalf("directory-only default returned ok=true")
			}
			if text := espInventoryText(esp, ukis, ok, numeric, 0, 1<<20); strings.Contains(text, "would free") {
				t.Errorf("directory-only default named UKIs as unneeded:\n%s", text)
			}
		})
	}
}

func TestInventoryProtectsLoaderEntryDefaultAndWithholdsOnDuplicateBLIIDs(t *testing.T) {
	esp := espWithUKIs(t, map[string]string{
		"a.efi": "7.3.0-a",
		"b.efi": "7.3.0-b",
		"c.efi": "7.3.0-c",
	}, 8192)
	// No default_entry in limine.conf: LoaderEntryDefault selects /B, so b.efi
	// must be protected as the default entry even while running c.efi.
	menu := "/A\n  path: boot():/EFI/Linux/a.efi\n/B\n  path: boot():/EFI/Linux/b.efi\n/C\n  path: boot():/EFI/Linux/c.efi\n"
	ukis, ok, _ := espInventory(esp, 512, espContext{Running: "7.3.0-c", DefaultID: "B", Menu: []byte(menu)})
	if !ok {
		t.Fatal("resolvable LoaderEntryDefault returned ok=false")
	}
	for _, u := range ukis {
		if ukiDisplayName(u.Name) == "b.efi" && !strings.Contains(strings.Join(u.Keep, ","), "the default entry") {
			t.Errorf("b.efi not kept as default entry via LoaderEntryDefault: %v", u.Keep)
		}
	}
	// An unresolvable LoaderEntryDefault withholds removal advice.
	if _, ok, _ := espInventory(esp, 512, espContext{Running: "7.3.0-c", DefaultID: "Missing", Menu: []byte(menu)}); ok {
		t.Error("unresolvable LoaderEntryDefault returned ok=true")
	}

	// Duplicate base IDs ("Dup" twice): Limine suffixes the second entry (e.g.
	// "Dup-2"), so a suffixed LoaderEntrySelected cannot be matched reliably.
	dupMenu := "default_entry: 1\n/Dup\n  path: boot():/EFI/Linux/a.efi\n/Dup\n  path: boot():/EFI/Linux/b.efi\n/C\n  path: boot():/EFI/Linux/c.efi\n"
	if _, ok, _ := espInventory(esp, 512, espContext{Running: "7.3.0-c", Selected: "Dup-2", Menu: []byte(dupMenu)}); ok {
		t.Error("duplicate BLI ID with suffixed LoaderEntrySelected returned ok=true")
	}

	// Non-empty LoaderEntrySelected or LoaderEntryDefault colliding with an
	// entry whose title Limine escapes differently (e.g. "/Rescue#1" before
	// "/Rescue--1", or literal slash "/Foo/Bar" before "/Foo-.Bar") withholds
	// removal advice.
	escapedMenu := "default_entry: 1\n/A\n  path: boot():/EFI/Linux/a.efi\n/Rescue#1\n  path: boot():/EFI/Linux/b.efi\n/Rescue--1\n  path: boot():/EFI/Linux/c.efi\n"
	if _, ok, _ := espInventory(esp, 512, espContext{Running: "7.3.0-a", Selected: "Rescue--1", Menu: []byte(escapedMenu)}); ok {
		t.Error("escaped BLI ID collision with /Rescue#1 and /Rescue--1 returned ok=true")
	}
	slashMenu := "/Foo/Bar\n  path: boot():/EFI/Linux/a.efi\n/Foo-.Bar\n  path: boot():/EFI/Linux/b.efi\n/C\n  path: boot():/EFI/Linux/c.efi\n"
	if _, ok, _ := espInventory(esp, 512, espContext{Running: "7.3.0-c", DefaultID: "Foo-.Bar", Menu: []byte(slashMenu)}); ok {
		t.Error("literal-slash BLI ID collision with /Foo/Bar and /Foo-.Bar returned ok=true")
	}

	// Signed default_entry ("+2") is a title, not a number, and "/++2" strips
	// only the single expansion '+', leaving title "+2".
	signedMenu := "default_entry: +2\n/Stock\n  path: boot():/EFI/Linux/a.efi\n/Decoy\n  path: boot():/EFI/Linux/b.efi\n/++2\n  path: boot():/EFI/Linux/c.efi\n"
	ukis, ok, numeric := espInventory(esp, 512, espContext{Running: "7.3.0-a", Menu: []byte(signedMenu)})
	if !ok || numeric {
		t.Fatalf("signed title default_entry: ok=%v numeric=%v, want true/false", ok, numeric)
	}
	for _, u := range ukis {
		switch ukiDisplayName(u.Name) {
		case "c.efi":
			if !strings.Contains(strings.Join(u.Keep, ","), "the default entry") {
				t.Errorf("c.efi (/++2) not kept as default entry: %v", u.Keep)
			}
		case "b.efi":
			if len(u.Keep) != 0 {
				t.Errorf("b.efi (/Decoy) wrongly kept for signed default +2: %v", u.Keep)
			}
		}
	}
	if _, ok, _ := espInventory(esp, 512, espContext{Running: "7.3.0-a", Selected: "NoSuchEntry", Menu: []byte(menu)}); ok {
		t.Error("unmatched LoaderEntrySelected returned ok=true")
	}

	// Conditional visibility rules (if_arch, if_fw_type, if_loader_arch, or
	// non-UEFI/Linux protocols) with a numeric default_entry can hide entries
	// and shift numbering; default_entry after an entry is valid in Limine v11.
	for _, tc := range []struct {
		name string
		menu string
	}{
		{"if_arch", "default_entry: 1\n/X86Only\n  if_arch: x86-64\n  path: boot():/EFI/Linux/a.efi\n/ARM\n  path: boot():/EFI/Linux/b.efi\n"},
		{"if_fw_type", "default_entry: 1\n/BIOSOnly\n  if_fw_type: bios\n  path: boot():/EFI/Linux/a.efi\n/UEFI\n  path: boot():/EFI/Linux/b.efi\n"},
		{"if_loader_arch", "default_entry: 1\n/X86Loader\n  if_loader_arch: x86-64\n  path: boot():/EFI/Linux/a.efi\n/ARM\n  path: boot():/EFI/Linux/b.efi\n"},
		{"bios protocol", "default_entry: 1\n/BIOS\n  protocol: bios_chainload\n  path: boot():/EFI/Linux/a.efi\n/UEFI\n  protocol: efi\n  path: boot():/EFI/Linux/b.efi\n"},
		{"late default_entry", "/A\n  path: boot():/EFI/Linux/a.efi\n/B\n  path: boot():/EFI/Linux/b.efi\ndefault_entry: 2\n"},
	} {
		if _, ok, _ := espInventory(esp, 512, espContext{Running: "7.3.0-c", Menu: []byte(tc.menu)}); ok {
			t.Errorf("%s: returned ok=true", tc.name)
		}
	}
}
