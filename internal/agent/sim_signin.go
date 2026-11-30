package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/omacom/omarchy-maclab/internal/sshsig"
)

// simMachineKey is the file the pretend Mac keeps its Machine key in, the
// seed in hex: made on its first sign-in, the same key from then on.
const simMachineKey = "sim-machine-key"

// SignWithMachineKey signs as the pretend Mac's desktop user: with
// MachineKey when a test set one, otherwise the key in its work dir. A Sim
// whose NoMachineKey is set has none.
func (s *Sim) SignWithMachineKey(_ context.Context, namespace string, message []byte) (string, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.NoMachineKey {
		return "", nil, errors.New("the desktop user has no Machine key yet (none at ~/.local/state/omarchy-m-test/machine-key or ~/.local/state/lab/machine-key)")
	}
	if s.MachineKey == nil {
		if s.WorkDir == "" {
			return "", nil, errors.New("the pretend Mac has no work dir to keep its Machine key in")
		}
		path := filepath.Join(s.WorkDir, simMachineKey)
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			seed := make([]byte, ed25519.SeedSize)
			rand.Read(seed)
			b = []byte(hex.EncodeToString(seed))
			err = os.WriteFile(path, b, 0o600)
		}
		if err != nil {
			return "", nil, err
		}
		seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return "", nil, errors.New("the pretend Mac's Machine key is no key")
		}
		s.MachineKey = ed25519.NewKeyFromSeed(seed)
	}
	return sshsig.PublicKey(s.MachineKey.Public().(ed25519.PublicKey)), sshsig.Sign(s.MachineKey, namespace, message), nil
}
