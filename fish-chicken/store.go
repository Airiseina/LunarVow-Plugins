package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Airiseina/local-plugins/fish-chicken/engines"
)

type cacheEntry struct {
	At         time.Time           `json:"at"`
	Candidates []engines.Candidate `json:"candidates"`
}
type diskState struct {
	Day    string                `json:"day"`
	Global int                   `json:"global"`
	Users  map[string]int        `json:"users"`
	Cache  map[string]cacheEntry `json:"cache"`
}
type Store struct {
	mu    sync.Mutex
	file  string
	state diskState
}

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	s := &Store{file: filepath.Join(dir, "state.json")}
	if info, err := os.Stat(s.file); err == nil && info.Size() > 16<<20 {
		return nil, errors.New("状态文件超过大小上限")
	}
	raw, err := os.ReadFile(s.file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err = json.Unmarshal(raw, &s.state); err != nil {
			return nil, errors.New("状态文件损坏，请备份并检查")
		}
	}
	if s.state.Users == nil {
		s.state.Users = map[string]int{}
	}
	if s.state.Cache == nil {
		s.state.Cache = map[string]cacheEntry{}
	}
	return s, nil
}
func cacheKey(image []byte, names []string) string {
	hash := sha256.Sum256(image)
	unique := map[string]bool{}
	for _, n := range names {
		unique[n] = true
	}
	sorted := []string{}
	for n := range unique {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	return hex.EncodeToString(hash[:]) + "|" + strings.Join(sorted, ",") + "|v1"
}
func (s *Store) save() error {
	f, err := os.CreateTemp(filepath.Dir(s.file), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		err = json.NewEncoder(f).Encode(s.state)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), s.file)
}
func (s *Store) prune(now time.Time, c Config) {
	sizes := map[string]int{}
	total := 0
	for k, v := range s.state.Cache {
		if now.Sub(v.At) >= time.Duration(c.CacheDays)*24*time.Hour || v.At.After(now) {
			delete(s.state.Cache, k)
		} else {
			raw, _ := json.Marshal(v)
			sizes[k] = len(raw)
			total += len(raw)
		}
	}
	// A byte budget also bounds idle heap when providers return long URLs/titles.
	for len(s.state.Cache) > c.CacheMax || total > 2<<20 {
		oldest := ""
		var at time.Time
		for k, v := range s.state.Cache {
			if oldest == "" || v.At.Before(at) || (v.At.Equal(at) && k < oldest) {
				oldest = k
				at = v.At
			}
		}
		delete(s.state.Cache, oldest)
		total -= sizes[oldest]
	}
}
func (s *Store) Get(key string, now time.Time, c Config) ([]engines.Candidate, bool) {
	if !c.CacheEnabled {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now, c)
	v, ok := s.state.Cache[key]
	return append([]engines.Candidate{}, v.Candidates...), ok
}
func (s *Store) Put(key string, v []engines.Candidate, now time.Time, c Config) error {
	if !c.CacheEnabled {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Cache[key] = cacheEntry{now, append([]engines.Candidate{}, v...)}
	s.prune(now, c)
	return s.save()
}
func (s *Store) Consume(user string, now time.Time, c Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	day := now.In(beijing).Format("2006-01-02")
	if s.state.Day != day {
		s.state.Day = day
		s.state.Global = 0
		s.state.Users = map[string]int{}
	}
	if s.state.Global >= c.GlobalQuota {
		return errors.New("今天的全局查询配额已用完，请明天再来")
	}
	if s.state.Users[user] >= c.UserQuota {
		return errors.New("你今天的查询配额已用完，请明天再来")
	}
	s.state.Global++
	s.state.Users[user]++
	s.prune(now, c)
	return s.save()
}
