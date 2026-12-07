package external

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

type commandResult struct {
	Origin       string `json:"origin,omitempty"`
	Acknowledged bool   `json:"acknowledged"`
	State        string `json:"state"`
	Result       string `json:"result"`
}

func loadState(path string) (map[string]commandResult, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]commandResult{}, nil
	}
	if err != nil {
		return nil, err
	}
	v := map[string]commandResult{}
	err = json.Unmarshal(raw, &v)
	return v, err
}
func saveState(path string, v map[string]commandResult) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".plugin-state-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, path)
}
func commandKey(id int64) string { return strconv.FormatInt(id, 10) }
