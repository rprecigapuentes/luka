package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type stateGood struct {
	Time     string `json:"time"`
	File     string `json:"file"`
	Revision int64  `json:"revision"`
	SHA256   string `json:"sha256"`
}

type stateProblem struct {
	Time    string `json:"time"`
	Message string `json:"message"`
}

// stateAck records the last acknowledgement attempt (R37.1b, R37.1c). Message
// never holds the token.
type stateAck struct {
	Time    string `json:"time"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	SHA256  string `json:"sha256"`
}

type stateDoc struct {
	LastGood    *stateGood    `json:"last_good,omitempty"`
	LastFailure *stateProblem `json:"last_failure,omitempty"`
	LastAck     *stateAck     `json:"last_ack,omitempty"`
}

// loadState reads D/state.json; a missing or corrupt file is an empty state.
func loadState(dir string) stateDoc {
	var s stateDoc
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return stateDoc{}
	}
	return s
}

// writeState replaces D/state.json atomically with mode 0600.
func writeState(dir string, s stateDoc) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "tmp-state-")
	if err != nil {
		return err
	}
	name := f.Name()
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, 0600)
	}
	if err == nil {
		err = os.Rename(name, filepath.Join(dir, "state.json"))
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// Status reports the newest copy of D/daily by the date in its file name
// (R36.5); its Age counts from the verification time in state.json when that
// record is for the same file, else from the start of the date. It returns the info together with ErrNoCopy when there is no copy
// and with ErrTooOld when maxAge is positive and Age exceeds it.
func Status(o Options, maxAge time.Duration) (StatusInfo, error) {
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	t := now()
	var info StatusInfo
	st := loadState(o.Dir)
	if st.LastFailure != nil {
		ts, _ := time.Parse(time.RFC3339, st.LastFailure.Time)
		info.LastFailure = &Problem{Time: ts, Message: st.LastFailure.Message}
	}
	names := listMatching(filepath.Join(o.Dir, "daily"), dailyRe)
	for i := len(names) - 1; i >= 0; i-- {
		d, err := time.ParseInLocation("2006-01-02", names[i][len("luka-"):len(names[i])-len(".tar")], t.Location())
		if err != nil {
			continue
		}
		info.HasCopy, info.File, info.Date, info.Age = true, names[i], d, t.Sub(d)
		// The copy's real moment is when it was verified (state.json), when that
		// record is for this very file and not in the future; otherwise the age
		// counts from the start of the file name's date.
		if g := st.LastGood; g != nil && g.File == names[i] {
			if made, perr := time.Parse(time.RFC3339, g.Time); perr == nil && !made.After(t) {
				info.Age = t.Sub(made)
			}
		}
		if maxAge > 0 && info.Age > maxAge {
			return info, ErrTooOld
		}
		return info, nil
	}
	return info, ErrNoCopy
}
