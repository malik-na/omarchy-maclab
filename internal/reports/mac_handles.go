package reports

// Mac handles: every lab Mac has a GitHub handle, shown to everyone beside
// its reports, with the state that says how far the lab vouches for it. The
// handle is pinned to the account id and shown as the account's handle
// now. A Mac is one device under an opaque device key, never its name, with
// every Machine key it has had: a reinstall gives the Mac a new key and it
// stays one Mac. labd writes here when a Maintainer assigns a handle, a Mac
// signs in or out, the M team changes, a person is Blocked or Forgotten and
// a Mac is Retired; the public pages read it without labd.db.

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// The states of a Mac handle.
const (
	// HandleValidated is a Mac signed in from the Mac as an M team member:
	// its runs are Verified runs.
	HandleValidated = "validated"
	// HandleNotOnTeam is a Mac signed in from the Mac as someone off the M team.
	HandleNotOnTeam = "not-on-team"
	// HandleNotValidated is a handle a Maintainer assigned, or one whose
	// Mac is not signed in from its latest Machine key.
	HandleNotValidated = "not-validated"
	// HandleRetired is a Retired Mac's handle, kept.
	HandleRetired = "retired"
	// HandleNone is a Mac with no handle.
	HandleNone = "none"
)

// HandleStateWords is a state as a page says it.
func HandleStateWords(state string) string {
	switch state {
	case HandleValidated:
		return "validated"
	case HandleNotOnTeam:
		return "not on M team"
	case HandleRetired:
		return "retired"
	case HandleNone:
		return "no handle"
	}
	return "not validated"
}

// MacHandle is one Mac's handle.
type MacHandle struct {
	DeviceKey string
	// AccountID and Handle are 0 and "" for a Mac with no handle.
	AccountID int64
	Handle    string
	// SignedIn is whether the Mac's latest Machine key is signed in as the
	// account; OnTeam whether the account is on the Omarchy M team.
	SignedIn, OnTeam bool
	Retired          bool
	// Standalone is a Mac the lab knows only by a Mac sign-in.
	Standalone bool
}

// State is the handle's state; a nil MacHandle is a Mac with none.
func (h *MacHandle) State() string {
	switch {
	case h == nil || h.Handle == "":
		return HandleNone
	case h.Retired:
		return HandleRetired
	case h.SignedIn && h.OnTeam:
		return HandleValidated
	case h.SignedIn:
		return HandleNotOnTeam
	}
	return HandleNotValidated
}

// Name is the handle, "" for none.
func (h *MacHandle) Name() string {
	if h == nil {
		return ""
	}
	return h.Handle
}

// ErrSignedInAs is why a handle was not assigned: the Mac is signed in
// from the Mac as another account, and only a replace overwrites that.
type ErrSignedInAs struct{ Handle string }

func (e ErrSignedInAs) Error() string {
	return fmt.Sprintf("the Mac is signed in from the Mac as @%s", e.Handle)
}

// ErrNoMac is the answer for a device key reports.db does not hold.
var ErrNoMac = errors.New("reports: no such Mac")

// NewDeviceKey is a new opaque device key.
func NewDeviceKey() string {
	b := make([]byte, 12)
	rand.Read(b)
	return "d" + hex.EncodeToString(b)
}

// SetOnMTeam is how reports.db asks whether a person is on the Omarchy M
// team now, for a handle's state; nil is nobody.
func (s *Store) SetOnMTeam(onTeam func(accountID int64) bool) { s.onTeam = onTeam }

func (s *Store) onMTeam(accountID int64) bool {
	return accountID != 0 && s.onTeam != nil && s.onTeam(accountID)
}

const handleColumns = `device_key, account_id, handle, signed_in, on_team, retired, standalone`

func scanHandle(row scanner) (*MacHandle, error) {
	var h MacHandle
	var account sql.NullInt64
	var handle sql.NullString
	err := row.Scan(&h.DeviceKey, &account, &handle, &h.SignedIn, &h.OnTeam, &h.Retired, &h.Standalone)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoMac
	}
	if err != nil {
		return nil, err
	}
	h.AccountID, h.Handle = account.Int64, handle.String
	return &h, nil
}

func handleIn(db queryer, deviceKey string) (*MacHandle, error) {
	return scanHandle(db.QueryRow(`SELECT `+handleColumns+` FROM mac_handles WHERE device_key = ?`, deviceKey))
}

// MacHandleOf is the handle of the Mac with that device key, or ErrNoMac.
func (s *Store) MacHandleOf(deviceKey string) (*MacHandle, error) { return handleIn(s.db, deviceKey) }

// MacHandleOfMachine is the handle of the Mac a Machine key is of, nil for
// a key no Mac holds.
func (s *Store) MacHandleOfMachine(machineID string) (*MacHandle, error) {
	h, err := scanHandle(s.db.QueryRow(`SELECT `+handleColumns+` FROM mac_handles WHERE device_key = (SELECT device_key FROM mac_handle_keys WHERE machine_id = ?)`, machineID))
	if errors.Is(err, ErrNoMac) {
		return nil, nil
	}
	return h, err
}

// DeviceKeyOf is the device key of the Mac a Machine key is of, "" for none.
func (s *Store) DeviceKeyOf(machineID string) (string, error) {
	var key string
	err := s.db.QueryRow(`SELECT device_key FROM mac_handle_keys WHERE machine_id = ?`, machineID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return key, err
}

// handlesByMachine is every Machine key's Mac handle.
func (s *Store) handlesByMachine() (map[string]*MacHandle, error) {
	rows, err := s.db.Query(`SELECT k.machine_id, h.device_key, h.account_id, h.handle, h.signed_in, h.on_team, h.retired, h.standalone FROM mac_handle_keys k JOIN mac_handles h ON h.device_key = k.device_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byMachine := map[string]*MacHandle{}
	for rows.Next() {
		var machine string
		var h MacHandle
		var account sql.NullInt64
		var handle sql.NullString
		if err := rows.Scan(&machine, &h.DeviceKey, &account, &handle, &h.SignedIn, &h.OnTeam, &h.Retired, &h.Standalone); err != nil {
			return nil, err
		}
		h.AccountID, h.Handle = account.Int64, handle.String
		byMachine[machine] = &h
	}
	return byMachine, rows.Err()
}

// withHandles gives each report its Mac's handle.
func (s *Store) withHandles(list []*Report) ([]*Report, error) {
	if len(list) == 0 {
		return list, nil
	}
	byMachine, err := s.handlesByMachine()
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		if r.MachineID != "" {
			r.Mac = byMachine[r.MachineID]
		}
	}
	return list, nil
}

// handleArgs are a handle's account id and handle as the table keeps them.
func handleArgs(accountID int64, handle string) (any, any) {
	if accountID == 0 || handle == "" {
		return nil, nil
	}
	return accountID, handle
}

// EnsureMac makes the row of a Mac labd enrolled, under that device key,
// when it has none: with that handle (0 and "" for none), Retired or not. A
// row a Mac sign-in made is the lab's Mac from then on, and takes the handle
// when it has none. A Mac whose handle a Block or a forgetting took keeps
// none.
func (s *Store) EnsureMac(deviceKey string, accountID int64, handle string, retired bool, at time.Time) error {
	account, name := handleArgs(accountID, handle)
	_, err := s.db.Exec(`INSERT INTO mac_handles (device_key, account_id, handle, retired, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (device_key) DO UPDATE SET standalone = 0,
			account_id = coalesce(mac_handles.account_id, excluded.account_id), handle = coalesce(mac_handles.handle, excluded.handle),
			updated_at = excluded.updated_at
		WHERE mac_handles.standalone = 1`, deviceKey, account, name, retired, at.UnixMicro())
	return err
}

// keyFree reports whether a Machine key may be the Mac's: it is the Mac's
// already, or no other Mac the lab enrolled holds it. A Mac known only by a
// sign-in, or Retired, gives its key up to a Mac that joins with it.
func keyFree(tx *sql.Tx, deviceKey, machineID string) (held string, free bool, err error) {
	var standalone, retired bool
	err = tx.QueryRow(`SELECT k.device_key, coalesce(h.standalone, 1), coalesce(h.retired, 0) FROM mac_handle_keys k LEFT JOIN mac_handles h ON h.device_key = k.device_key WHERE k.machine_id = ?`, machineID).Scan(&held, &standalone, &retired)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", true, nil
	case err != nil:
		return "", false, err
	}
	return held, held == deviceKey || standalone || retired, nil
}

// MachineKeyFree reports whether a report signed by that Machine key may
// be the report of the Mac with that device key (keyFree).
func (s *Store) MachineKeyFree(deviceKey, machineID string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	_, free, err := keyFree(tx, deviceKey, machineID)
	return free, err
}

// AddMachineKey ties a Machine key to the Mac, which keeps the keys it had:
// a reinstalled Mac is the same Mac. It is false, and changes nothing, for
// a key another Mac the lab enrolled holds. A key that came with a Retired
// Mac, or with a Mac known only by its sign-in, proves it is this Mac: every
// key of that one moves to this one, and that one goes.
//
// A key added is the Mac's current key, as when it signs a report it sent;
// TieMachineKey ties a key and leaves which key is current alone.
func (s *Store) AddMachineKey(deviceKey, machineID string, at time.Time) (bool, error) {
	return s.addMachineKey(deviceKey, machineID, at, true)
}

// TieMachineKey is AddMachineKey for a key the Mac is known by, not one it
// used now: a key it already holds stays as current as it was.
func (s *Store) TieMachineKey(deviceKey, machineID string, at time.Time) (bool, error) {
	return s.addMachineKey(deviceKey, machineID, at, false)
}

func (s *Store) addMachineKey(deviceKey, machineID string, at time.Time, use bool) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if ok, err := s.addMachineKeyIn(tx, deviceKey, machineID, at, use); err != nil || !ok {
		return false, err
	}
	return true, tx.Commit()
}

// addMachineKeyIn is addMachineKey in tx.
func (s *Store) addMachineKeyIn(tx *sql.Tx, deviceKey, machineID string, at time.Time, use bool) (bool, error) {
	held, free, err := keyFree(tx, deviceKey, machineID)
	if err != nil || !free {
		return false, err
	}
	if held == deviceKey {
		if !use {
			return true, nil
		}
		// A key the Mac had before, used again, is its current key again.
		if _, _, err := s.used(tx, machineID, at); err != nil {
			return false, err
		}
		return true, nil
	}
	if _, err := handleIn(tx, deviceKey); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`INSERT INTO mac_handle_keys (machine_id, device_key, created_at, used_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (machine_id) DO UPDATE SET device_key = excluded.device_key, created_at = excluded.created_at, used_at = excluded.used_at`, machineID, deviceKey, at.UnixMicro(), at.UnixMicro()); err != nil {
		return false, err
	}
	if held != "" {
		if _, err := tx.Exec(`UPDATE mac_handle_keys SET device_key = ? WHERE device_key = ?`, deviceKey, held); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`DELETE FROM mac_handles WHERE device_key = ?`, held); err != nil {
			return false, err
		}
	}
	if _, err := s.settle(tx, deviceKey, at); err != nil {
		return false, err
	}
	return true, nil
}

// used makes the Machine key its Mac's current key, as of at, and sets the
// Mac's state from it. It gives the Mac as it was and is; a key no Mac
// holds changes nothing, and gives nil both.
func (s *Store) used(tx *sql.Tx, machineID string, at time.Time) (before, after *MacHandle, err error) {
	var key string
	err = tx.QueryRow(`UPDATE mac_handle_keys SET used_at = max(used_at, ?) WHERE machine_id = ? RETURNING device_key`, at.UnixMicro(), machineID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if before, err = s.settle(tx, key, at); err != nil {
		return nil, nil, err
	}
	after, err = handleIn(tx, key)
	return before, after, err
}

// replaced reports whether a Mac's handle, before and after, went from one
// account to another signed in from the Mac: what the People record is
// told.
func replaced(before, after *MacHandle) bool {
	return before != nil && before.Handle != "" && after != nil && after.SignedIn && after.AccountID != before.AccountID
}

// settle sets a Mac's state from its current Machine key, the one tied to
// it, signing a report or signed in last: signed in, the Mac's handle is that sign-in's account;
// not, the handle stays and is not validated. It gives the Mac as it was.
func (s *Store) settle(tx *sql.Tx, deviceKey string, at time.Time) (before *MacHandle, err error) {
	before, err = handleIn(tx, deviceKey)
	if err != nil {
		return nil, err
	}
	var account sql.NullInt64
	var handle sql.NullString
	err = tx.QueryRow(`SELECT s.account_id, s.handle FROM mac_handle_keys k LEFT JOIN mac_sign_ins s ON s.machine_id = k.machine_id
		WHERE k.device_key = ? ORDER BY max(k.used_at, coalesce(s.updated_at, 0)) DESC, k.id DESC LIMIT 1`, deviceKey).Scan(&account, &handle)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if account.Valid {
		_, err = tx.Exec(`UPDATE mac_handles SET account_id = ?, handle = ?, signed_in = 1, on_team = ?, updated_at = ? WHERE device_key = ?`,
			account.Int64, handle.String, s.onMTeam(account.Int64), at.UnixMicro(), deviceKey)
	} else {
		_, err = tx.Exec(`UPDATE mac_handles SET signed_in = 0, on_team = ?, updated_at = ? WHERE device_key = ?`,
			s.onMTeam(before.AccountID), at.UnixMicro(), deviceKey)
	}
	return before, err
}

// settleMachine settles the Mac a Machine key is of, after a sign-in or a
// sign-out of that key. A key no Mac holds that is signed in makes a Mac of
// its own, known only by its sign-in. It gives the Mac as it was and is,
// nil before for a new one and nil both for a key that is neither.
func (s *Store) settleMachine(tx *sql.Tx, machineID string, at time.Time) (before, after *MacHandle, err error) {
	var key string
	err = tx.QueryRow(`SELECT device_key FROM mac_handle_keys WHERE machine_id = ?`, machineID).Scan(&key)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var signedIn bool
		if err := tx.QueryRow(`SELECT count(*) > 0 FROM mac_sign_ins WHERE machine_id = ?`, machineID).Scan(&signedIn); err != nil || !signedIn {
			return nil, nil, err
		}
		key = NewDeviceKey()
		if _, err := tx.Exec(`INSERT INTO mac_handles (device_key, standalone, updated_at) VALUES (?, 1, ?)`, key, at.UnixMicro()); err != nil {
			return nil, nil, err
		}
		if _, err := tx.Exec(`INSERT INTO mac_handle_keys (machine_id, device_key, created_at, used_at) VALUES (?, ?, ?, ?)`, machineID, key, at.UnixMicro(), at.UnixMicro()); err != nil {
			return nil, nil, err
		}
		if _, err := s.settle(tx, key, at); err != nil {
			return nil, nil, err
		}
	case err != nil:
		return nil, nil, err
	default:
		if before, err = s.settle(tx, key, at); err != nil {
			return nil, nil, err
		}
	}
	after, err = handleIn(tx, key)
	return before, after, err
}

// settleMachineNow is settleMachine in a transaction of its own.
func (s *Store) settleMachineNow(machineID string, at time.Time) (before, after *MacHandle, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	if before, after, err = s.settleMachine(tx, machineID, at); err != nil {
		return nil, nil, err
	}
	return before, after, tx.Commit()
}

// AssignHandle gives the Mac that handle, a Maintainer's assignment: not
// validated until the Mac signs in as that account. A Mac signed in from
// the Mac as another account keeps its handle unless replace is true; then
// its Machine keys are signed out and the new handle is not validated. It
// gives the Mac as it was.
func (s *Store) AssignHandle(deviceKey string, accountID int64, handle string, replace bool, at time.Time) (*MacHandle, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	before, err := handleIn(tx, deviceKey)
	if err != nil {
		return nil, err
	}
	if before.SignedIn && before.AccountID != accountID && !replace {
		return before, ErrSignedInAs{before.Handle}
	}
	if replace {
		if _, err := tx.Exec(`DELETE FROM mac_sign_ins WHERE account_id != ? AND machine_id IN (SELECT machine_id FROM mac_handle_keys WHERE device_key = ?)`, accountID, deviceKey); err != nil {
			return nil, err
		}
	}
	account, name := handleArgs(accountID, handle)
	if _, err := tx.Exec(`UPDATE mac_handles SET account_id = ?, handle = ?, updated_at = ? WHERE device_key = ?`, account, name, at.UnixMicro(), deviceKey); err != nil {
		return nil, err
	}
	// The handle as GitHub just said it, everywhere the account is.
	if account != nil {
		if err := renameIn(tx, accountID, handle, at); err != nil {
			return nil, err
		}
	}
	if _, err := s.settle(tx, deviceKey, at); err != nil {
		return nil, err
	}
	return before, tx.Commit()
}

// RenameHandle shows the account's handle as it is now on every Mac it is
// the handle of, and on its Mac sign-ins. What reports were stamped with
// stays.
func (s *Store) RenameHandle(accountID int64, handle string, at time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := renameIn(tx, accountID, handle, at); err != nil {
		return err
	}
	return tx.Commit()
}

func renameIn(tx *sql.Tx, accountID int64, handle string, at time.Time) error {
	if _, err := tx.Exec(`UPDATE mac_handles SET handle = ?, updated_at = ? WHERE account_id = ? AND handle IS NOT ?`, handle, at.UnixMicro(), accountID, handle); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE mac_sign_ins SET handle = ? WHERE account_id = ? AND handle != ?`, handle, accountID, handle)
	return err
}

// SetOnTeam says on every Mac whose handle is the account's whether it is
// on the M team now.
func (s *Store) SetOnTeam(accountID int64, on bool, at time.Time) error {
	_, err := s.db.Exec(`UPDATE mac_handles SET on_team = ?, updated_at = ? WHERE account_id = ? AND on_team != ?`, on, at.UnixMicro(), accountID, on)
	return err
}

// ClearHandlesOf signs out every Mac signed in as the account and takes
// its handle off every Mac, in one transaction, for a Block: those Macs
// show no handle. It says how many Macs were signed out.
func (s *Store) ClearHandlesOf(accountID int64, at time.Time) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM mac_sign_ins WHERE account_id = ?`, accountID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE mac_handles SET account_id = NULL, handle = NULL, signed_in = 0, on_team = 0, updated_at = ? WHERE account_id = ?`, at.UnixMicro(), accountID); err != nil {
		return 0, err
	}
	return int(n), tx.Commit()
}

// RetireMac marks the Mac Retired: its handle stays, greyed.
func (s *Store) RetireMac(deviceKey string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE mac_handles SET retired = 1, updated_at = ? WHERE device_key = ? AND retired = 0`, at.UnixMicro(), deviceKey)
	return err
}

// SettleAll makes a Mac of each Machine key signed in that no Mac holds,
// then sets every Mac's state again: what labd does when it starts, so an
// M team change made while it was away is shown.
func (s *Store) SettleAll(at time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	machines, err := column(tx, `SELECT machine_id FROM mac_sign_ins WHERE machine_id NOT IN (SELECT machine_id FROM mac_handle_keys) ORDER BY id`)
	if err != nil {
		return err
	}
	for _, machine := range machines {
		if _, _, err := s.settleMachine(tx, machine, at); err != nil {
			return err
		}
	}
	keys, err := column(tx, `SELECT device_key FROM mac_handles`)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if _, err := s.settle(tx, key, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// column is the one column a query gives.
func column(tx *sql.Tx, query string) ([]string, error) {
	rows, err := tx.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, rows.Err()
}
