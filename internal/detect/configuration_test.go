package detect

import "testing"

// The table holds the boards Apple sold with one Configuration: 29 of the
// 59 in the device list (research/09-configurations.md).
func TestTheTableHoldsTheBoardsWithOneConfiguration(t *testing.T) {
	if len(oneConfiguration) != 29 {
		t.Fatalf("the table holds %d boards, want 29", len(oneConfiguration))
	}
	for board, want := range map[string][2]int{
		"j274": {8, 8}, "j457": {8, 7}, "j316s": {10, 16}, "j416s": {12, 19}, "j514m": {14, 30}, "j516c": {16, 40},
		"j773g": {10, 10}, "j700": {6, 5}, "j716s": {18, 20}, "j873g": {12, 12},
	} {
		cpu, gpu, ok := OneConfiguration(board)
		if !ok || cpu != want[0] || gpu != want[1] {
			t.Errorf("%s: %d CPU, %d GPU, %v; want %v", board, cpu, gpu, ok, want)
		}
	}
	for _, board := range []string{"j314s", "j313", "j414c", "j416c", "j375d", "j773s", "", "j999"} {
		if _, _, ok := OneConfiguration(board); ok {
			t.Errorf("%s was sold with more than one Configuration, or is unknown, and is in the table", board)
		}
	}
}

func TestBoardIsTheFirstCompatibleOfTheDeviceTree(t *testing.T) {
	for _, c := range []struct {
		compatible []string
		want       string
	}{
		{[]string{"apple,j314s", "apple,t6000", "apple,arm-platform"}, "j314s"},
		{[]string{"apple,j416c", "apple,t6021"}, "j416c"},
		{nil, ""},
		{[]string{"qemu,virt"}, ""},
	} {
		if got := Board(c.compatible); got != c.want {
			t.Errorf("Board(%v) = %q, want %q", c.compatible, got, c.want)
		}
	}
}

func TestCoreCountsAreReadFromAKernelLog(t *testing.T) {
	const m2max = `Sep 27 00:34:30 omarchy-m2-max kernel: Booting Linux on physical CPU 0x0000000000 [0x612f0240]
Sep 27 00:34:30 omarchy-m2-max kernel: smp: Bringing up secondary CPUs ...
Sep 27 00:34:30 omarchy-m2-max kernel: smp: Brought up 1 node, 12 CPUs
Sep 27 00:34:31 omarchy-m2-max kernel: asahi 406400000.gpu:   Number of cores: 40
Sep 27 00:34:31 omarchy-m2-max kernel: asahi 406400000.gpu:   Active cores: 30
`
	if cpu, gpu := CoreCounts(m2max); cpu != 12 || gpu != 30 {
		t.Fatalf("an M2 Max's log: %d CPU, %d GPU", cpu, gpu)
	}
	const monotonic = "[    0.412345] smp: Brought up 1 node, 10 CPUs\n[    3.100000] asahi 406400000.gpu:   Active cores: 16\n"
	if cpu, gpu := CoreCounts(monotonic); cpu != 10 || gpu != 16 {
		t.Fatalf("an M1 Pro's log: %d CPU, %d GPU", cpu, gpu)
	}
	const m3air = `[    0.268877] archlinux kernel: smp: Brought up 1 node, 8 CPUs
[    2.719048] archlinux kernel: aurora 292400000.gpu: Probing...
[    2.719265] archlinux kernel: aurora 292400000.gpu: G15G: T8122 revision 2.0 identity admitted (10 active / 10 slots)
`
	if cpu, gpu := CoreCounts(m3air); cpu != 8 || gpu != 10 {
		t.Fatalf("an M3 Air's log: %d CPU, %d GPU", cpu, gpu)
	}
	const m3pro = `[    0.273900] archlinux kernel: smp: Brought up 1 node, 12 CPUs
[    1.618165] archlinux kernel: aurora-g15 292400000.gpu: T6030 G15S: power acknowledged, version=0x7031100 counts=0x110209 core-mask=0x7fdff
[    1.618168] archlinux kernel: aurora-g15 292400000.gpu: T6030 G15S: cores enabled per cluster: [9, 9]
`
	if cpu, gpu := CoreCounts(m3pro); cpu != 12 || gpu != 18 {
		t.Fatalf("an M3 Pro's log: %d CPU, %d GPU", cpu, gpu)
	}
	const m3max = `[    0.273900] smp: Brought up 1 node, 16 CPUs
[    1.618168] aurora-g15 292400000.gpu: T6031 G15C: cores enabled per cluster: [10, 10, 10, 10]
`
	if cpu, gpu := CoreCounts(m3max); cpu != 16 || gpu != 40 {
		t.Fatalf("an M3 Max's log: %d CPU, %d GPU", cpu, gpu)
	}
	const m4 = `[    0.273900] smp: Brought up 1 node, 10 CPUs
[    1.618168] aurora-g16 292400000.gpu: M4 G16G: 10 cores enabled
`
	if cpu, gpu := CoreCounts(m4); cpu != 10 || gpu != 10 {
		t.Fatalf("an M4's log: %d CPU, %d GPU", cpu, gpu)
	}
	const m4air = `[    0.371799] archlinux kernel: smp: Brought up 1 node, 10 CPUs
[    5.149949] archlinux kernel: aurora-g16 302600000.gpu: T8132: 10 cores enabled
`
	if cpu, gpu := CoreCounts(m4air); cpu != 10 || gpu != 10 {
		t.Fatalf("an M4 Air's log: %d CPU, %d GPU", cpu, gpu)
	}
	const malformedG15 = `[    0.273900] smp: Brought up 1 node, 12 CPUs
[    1.618168] aurora-g15 292400000.gpu: T6030 G15S: cores enabled per cluster: [8 9, 9]
`
	if cpu, gpu := CoreCounts(malformedG15); cpu != 12 || gpu != 0 {
		t.Fatalf("a malformed G15 cluster vector: %d CPU, %d GPU (want 12, 0)", cpu, gpu)
	}
	const zeroClusterG15 = `[    0.273900] smp: Brought up 1 node, 12 CPUs
[    1.618168] aurora-g15 292400000.gpu: T6030 G15S: cores enabled per cluster: [0, 9]
`
	if cpu, gpu := CoreCounts(zeroClusterG15); cpu != 12 || gpu != 0 {
		t.Fatalf("a zero-core G15 cluster vector: %d CPU, %d GPU (want 12, 0)", cpu, gpu)
	}
	const multilineG15 = "[    0.273900] smp: Brought up 1 node, 12 CPUs\n[    1.618168] aurora-g15 292400000.gpu: T6030 G15S: cores enabled per cluster: [9,\n9]\n"
	if cpu, gpu := CoreCounts(multilineG15); cpu != 12 || gpu != 0 {
		t.Fatalf("a multiline G15 cluster vector: %d CPU, %d GPU (want 12, 0)", cpu, gpu)
	}
	const overflowG15 = "[    0.273900] smp: Brought up 1 node, 12 CPUs\n[    1.618168] aurora-g15 292400000.gpu: T6030 G15S: cores enabled per cluster: [9223372036854775807, 1]\n"
	if cpu, gpu := CoreCounts(overflowG15); cpu != 12 || gpu != 0 {
		t.Fatalf("an overflowing G15 cluster vector: %d CPU, %d GPU (want 12, 0)", cpu, gpu)
	}
	const multilineG16 = "[    0.273900] smp: Brought up 1 node, 10 CPUs\n[    1.618168] aurora-g16 292400000.gpu: M4 G16G:\n10 cores enabled\n"
	if cpu, gpu := CoreCounts(multilineG16); cpu != 10 || gpu != 0 {
		t.Fatalf("a multiline G16 line: %d CPU, %d GPU (want 10, 0)", cpu, gpu)
	}
	const overflowG16 = "[    0.273900] smp: Brought up 1 node, 10 CPUs\n[    1.618168] aurora-g16 292400000.gpu: M4 G16G: 9223372036854775808 cores enabled\n"
	if cpu, gpu := CoreCounts(overflowG16); cpu != 10 || gpu != 0 {
		t.Fatalf("an overflowing G16 count: %d CPU, %d GPU (want 10, 0)", cpu, gpu)
	}
	if cpu, gpu := CoreCounts("[    0.4] smp: Brought up 1 node, 8 CPUs\n"); cpu != 8 || gpu != 0 {
		t.Fatalf("a log with no GPU line: %d CPU, %d GPU", cpu, gpu)
	}
	if cpu, gpu := CoreCounts("[    0.000000] Linux version 7.1\n"); cpu != 0 || gpu != 0 {
		t.Fatalf("a log with neither line: %d CPU, %d GPU", cpu, gpu)
	}
	if cpu, _ := CoreCounts("smp: Brought up 1 node, 1 CPU\n"); cpu != 1 {
		t.Fatalf("one CPU: %d", cpu)
	}
}
