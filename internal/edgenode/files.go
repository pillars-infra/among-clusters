package edgenode

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// writePrivate replaces a file atomically so a crash cannot leave half a state.
func writePrivate(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".tmp-*") // created with mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return retry(func() error { return os.Rename(file.Name(), path) })
}

// retry absorbs the short sharing violations Windows reports while another
// process reads or replaces the same file.
func retry(operation func() error) error {
	var err error
	for attempt := range 10 {
		if err = operation(); err == nil || errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	return err
}

func readJSON(path string, value any) error {
	var raw []byte
	err := retry(func() (err error) { raw, err = os.ReadFile(path); return err })
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, value)
}
