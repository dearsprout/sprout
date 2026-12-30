package reset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	contract "github.com/dearsprout/sprout/internal/features/reset/contract"
)

// Journal uses a directory capability; even an intermediate symlink cannot
// redirect a reset marker into another instance.
type Journal struct{ Home string }

func (j Journal) Read(ctx context.Context) (contract.State, error) {
	var state contract.State
	if err := ctx.Err(); err != nil {
		return state, err
	}
	r, err := os.OpenRoot(j.Home)
	if err != nil {
		return state, err
	}
	defer r.Close()
	info, err := r.Lstat("reset-state.json")
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if !info.Mode().IsRegular() {
		return state, errors.New("reset state is not a regular file")
	}
	f, err := r.Open("reset-state.json")
	if err != nil {
		return state, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 4096))
	d.DisallowUnknownFields()
	if err := d.Decode(&state); err != nil {
		return state, fmt.Errorf("read reset state: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return state, errors.New("invalid reset state trailer")
	}
	if state.Epoch == 0 && (state.AtMS != 0 || state.Pending) || state.Epoch > 0 && state.AtMS <= 0 {
		return state, errors.New("invalid reset cursor")
	}
	return state, nil
}
func (j Journal) Write(ctx context.Context, state contract.State) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r, err := os.OpenRoot(j.Home)
	if err != nil {
		return err
	}
	defer r.Close()
	// Exclusive creation prevents following a pre-existing temporary symlink.
	_ = r.Remove(".reset-state.tmp")
	f, err := r.OpenFile(".reset-state.tmp", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer r.Remove(".reset-state.tmp")
	encErr := json.NewEncoder(f).Encode(state)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(encErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := r.Rename(".reset-state.tmp", "reset-state.json"); err != nil {
		return err
	}
	dir, err := r.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
