package agent

import (
	"bytes"
	"context"
	"testing"

	"github.com/omacom/omarchy-maclab/internal/api"
)

func TestNotifyRebootWarningIsOnUntilTheVolunteerTurnsItOff(t *testing.T) {
	cfg := jobsCfg(t, api.KindVolunteer)
	if off, err := loadRebootWarningOff(cfg); off || err != nil {
		t.Fatalf("reboot warning off = %v, %v before anyone asked; want on", off, err)
	}
	for _, tc := range []struct {
		choice  string
		wantOff bool
	}{{"off", true}, {"on", false}} {
		if err := notifyCmd(context.Background(), cfg, nil, []string{"--reboot-warning", tc.choice}, &bytes.Buffer{}); err != nil {
			t.Fatalf("notify --reboot-warning %s: %v", tc.choice, err)
		}
		if off, err := loadRebootWarningOff(cfg); off != tc.wantOff || err != nil {
			t.Fatalf("after notify --reboot-warning %s: off = %v, %v; want %v", tc.choice, off, err, tc.wantOff)
		}
	}
}

func TestNotifyRebootWarningTakesOnlyOnOrOffAndLeavesTheChoiceAlone(t *testing.T) {
	cfg := jobsCfg(t, api.KindVolunteer)
	if err := notifyCmd(context.Background(), cfg, nil, []string{"--reboot-warning", "off"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"--reboot-warning"}, {"--reboot-warning", "maybe"}, {"--reboot-warning", ""}, {"--reboot-warning", "OFF"}, {"--reboot-warning", "on", "extra"}} {
		if err := notifyCmd(context.Background(), cfg, nil, bad, &bytes.Buffer{}); err == nil {
			t.Errorf("notify %v was accepted", bad)
		}
	}
	if off, _ := loadRebootWarningOff(cfg); !off {
		t.Fatal("a refused notify changed the choice")
	}
}

func TestALabOwnedMacCannotTurnTheRebootWarningOff(t *testing.T) {
	cfg := jobsCfg(t, api.KindLabOwned)
	if err := notifyCmd(context.Background(), cfg, nil, []string{"--reboot-warning", "off"}, &bytes.Buffer{}); err == nil {
		t.Fatal("a Lab-owned Mac accepted notify --reboot-warning off")
	}
	if off, _ := loadRebootWarningOff(cfg); off {
		t.Fatal("a Lab-owned Mac got the reboot warning turned off")
	}
}
