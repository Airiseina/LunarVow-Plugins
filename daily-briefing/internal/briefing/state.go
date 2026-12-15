package briefing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	external "github.com/Airiseina/LunarVow/sdk/external"
	"golang.org/x/text/unicode/norm"
)

type Pending struct {
	Fingerprints []string  `json:"fingerprints"`
	At           time.Time `json:"at"`
}

const deliveredTTL = 24 * time.Hour

type Disk struct {
	Config    Config                 `json:"config"`
	Enabled   bool                   `json:"enabled"`
	Version   int64                  `json:"version"`
	Pending   map[int64]Pending      `json:"pending"`
	Delivered map[string]time.Time   `json:"delivered"`
	X         map[string][]time.Time `json:"x"`
}
type State struct {
	mu   sync.Mutex
	path string
	d    Disk
}

func OpenState(path string, c Config) (*State, error) {
	s := &State{path: path, d: Disk{Config: c, Enabled: true, Pending: map[int64]Pending{}, Delivered: map[string]time.Time{}, X: map[string][]time.Time{}}}
	b, e := os.ReadFile(path)
	if e == nil {
		if json.Unmarshal(b, &s.d) != nil {
			return nil, errors.New("业务状态无效")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, errors.New("无法读取业务状态")
	}
	return s, nil
}
func atomicJSON(path string, v any) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return errors.New("无法创建状态目录")
	}
	b, e := json.Marshal(v)
	if e != nil {
		return errors.New("状态编码失败")
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".briefing-*")
	if e != nil {
		return errors.New("无法创建状态文件")
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), path)
	}
	if e != nil {
		return errors.New("状态保存失败")
	}
	return nil
}
func (s *State) edit(fn func(*Disk)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.d)
	var d Disk
	_ = json.Unmarshal(b, &d)
	fn(&d)
	if e := atomicJSON(s.path, d); e != nil {
		return e
	}
	s.d = d
	return nil
}
func (s *State) Snapshot() Disk {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.d)
	var d Disk
	_ = json.Unmarshal(b, &d)
	return d
}
func CanonicalURL(raw string) string {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil {
		return ""
	}
	u.Fragment = ""
	u.Host = strings.ToLower(u.Host)
	q := u.Query()
	for k := range q {
		l := strings.ToLower(k)
		if strings.HasPrefix(l, "utm_") || l == "spm" || l == "fbclid" || l == "gclid" || l == "ref" {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}
func NormalTitle(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(norm.NFKC.String(s)), unicode.IsSpace), " ")
}
func Fingerprints(c Candidate) []string {
	out := []string{}
	for _, v := range []string{"u:" + CanonicalURL(c.URL), "t:" + NormalTitle(c.Title)} {
		h := sha256.Sum256([]byte(v))
		out = append(out, hex.EncodeToString(h[:]))
	}
	return out
}
func Delivered(c Candidate, d Disk, now time.Time) bool {
	for _, f := range Fingerprints(c) {
		if t, ok := d.Delivered[f]; ok && now.Sub(t) < deliveredTTL {
			return true
		}
	}
	return false
}
func (s *State) Track(id int64, fps []string, now time.Time) error {
	return s.edit(func(d *Disk) { d.Pending[id] = Pending{Fingerprints: fps, At: now} })
}
func (s *State) Reconcile(runs []external.Run, now time.Time) error {
	return s.edit(func(d *Disk) {
		for f, t := range d.Delivered {
			if now.Sub(t) >= deliveredTTL {
				delete(d.Delivered, f)
			}
		}
		known := map[int64]bool{}
		for _, r := range runs {
			known[r.ID] = true
			p, ok := d.Pending[r.ID]
			if !ok {
				continue
			}
			for _, v := range r.Report {
				if v.State == "confirmed" {
					at := now
					if r.FinishedAt != nil {
						at = *r.FinishedAt
					} else if !r.CreatedAt.IsZero() {
						at = r.CreatedAt
					}
					if now.Sub(at) < deliveredTTL {
						for _, f := range p.Fingerprints {
							d.Delivered[f] = at
						}
					}
					delete(d.Pending, r.ID)
					break
				}
			}
		}
		for id, p := range d.Pending {
			if !known[id] || now.Sub(p.At) >= 72*time.Hour {
				delete(d.Pending, id)
			}
		}
	})
}
func (s *State) ReserveX(key string, now time.Time) (bool, error) {
	allowed := false
	e := s.edit(func(d *Disk) {
		v := []time.Time{}
		for _, t := range d.X[key] {
			if now.Sub(t) < 24*time.Hour {
				v = append(v, t)
			}
		}
		if len(v) < 2 {
			v = append(v, now)
			allowed = true
		}
		d.X[key] = v
	})
	return allowed && e == nil, e
}
