package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"time"

	"github.com/omacom/omarchy-maclab/internal/api"
	"github.com/omacom/omarchy-maclab/internal/client"
)

// openBrowser opens an address in the person's browser, as well as it can:
// lab prints the address in any case. Tests replace it.
var openBrowser = func(address string) {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.Command(name, address)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}

// signInWait is how long one wait for the sign-in to end asks labd for.
var signInWait = 25 * time.Second

// signIn is `lab sign-in <mac>`: labd gives an address, the person signs in
// with GitHub there, and labd has the Mac's lab-agent sign its challenge.
func signIn(ctx context.Context, c *client.Client, mac string, replace bool, out io.Writer) error {
	t, err := c.StartSignIn(ctx, mac, replace)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Sign in with GitHub, as yourself, in your browser:\n  %s\nlab waits for it until %s.\n", t.URL, t.Expires.Local().Format("15:04"))
	openBrowser(t.URL)
	for {
		now, err := c.WaitSignIn(ctx, mac, t.ID, signInWait)
		if err != nil {
			return err
		}
		switch now.State {
		case api.MacSignInDone:
			fmt.Fprintln(out, now.Message)
			return nil
		case api.MacSignInRefused:
			return errors.New(now.Message)
		}
	}
}
