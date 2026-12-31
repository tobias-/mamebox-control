//go:build !bootselector

package firmware

import (
	"errors"
	"io/fs"
	"strings"

	"github.com/soypat/lfs"
)

const (
	historyPath = "history.log"
	historyTemp = "/tmp/history"
	historyMax  = 16
)

// Keep terminal controls and separators out of build labels.
func historyLabel(s string) string {
	if s == "" || len(s) > 24 {
		return "unknown"
	}
	for i := range len(s) {
		if s[i] < 33 || s[i] > 126 {
			return "unknown"
		}
	}
	return s
}

func (m *bootManager) historyRows() ([]string, bool) {
	var info lfs.FileInfo
	if err := m.vol.fs.Stat(historyPath, &info); errors.Is(err, fs.ErrNotExist) {
		return nil, true
	} else if err != nil {
		return nil, false
	}
	var buf [historyMax * 256]byte
	n, ok := m.vol.readSmall(historyPath, buf[:])
	if !ok || buf[n-1] != '\n' {
		return nil, false
	}
	rows := strings.Split(string(buf[:n-1]), "\n")
	if len(rows) > historyMax {
		return nil, false
	}
	for _, row := range rows {
		if len(row) == 0 || len(row) >= 256 {
			return nil, false
		}
		for i := range len(row) {
			if row[i] < 32 || row[i] > 126 {
				return nil, false
			}
		}
	}
	// The selector consumes the request before jumping. A consumed
	// request alone cannot tell us whether power failed or USB failed.
	last := rows[0]
	if strings.HasSuffix(last, " pending") && m.next == noSlot && !m.trial {
		result := " unconfirmed (trial skipped or interrupted)"
		if strings.Contains(last, "->"+m.active.name()+" ") {
			result = " confirmed " + historyLabel(buildVersion) + "@" + historyLabel(buildRevision)
		}
		rows[0] = strings.TrimSuffix(last, " pending") + result
	}
	return rows, true
}

func (m *bootManager) history() string {
	if m.vol == nil {
		return "History unavailable.\r\n"
	}
	rows, ok := m.historyRows()
	if !ok {
		return "Cannot read upgrade history.\r\n"
	}
	if len(rows) == 0 {
		return "No upgrade history.\r\n"
	}
	return strings.Join(rows, "\r\n") + "\r\n"
}

// Best effort only. Never change boot selection or remount the live
// volume for diagnostics. A failed write leaves the old log in place.
func (m *bootManager) saveHistory(rows []string) {
	if m.vol == nil || len(rows) == 0 {
		return
	}
	data := []byte(strings.Join(rows[:min(len(rows), historyMax)], "\n") + "\n")
	v := m.vol
	var f lfs.File
	if v.fs.OpenFile(&f, historyTemp, lfs.Create|lfs.WriteOnly|lfs.Truncate) != nil {
		return
	}
	n, err := f.Write(data)
	ok := err == nil && n == len(data) && f.Sync() == nil
	if f.Close() != nil || !ok || v.fs.Rename(historyTemp, historyPath) != nil {
		log.Warn().Msg("Cannot save upgrade history")
	}
}

func (m *bootManager) attempt(id slot, kind, outcome string) {
	if m.vol == nil {
		return
	}
	rows, ok := m.historyRows()
	if !ok {
		return
	}
	m.addHistory(rows, id, kind, outcome)
}

func (m *bootManager) addHistory(rows []string, id slot, kind, outcome string) {
	row := kind + " " + m.active.name() + "->" + id.name() + " from=" +
		historyLabel(buildVersion) + "@" + historyLabel(buildRevision) + " " + outcome
	m.saveHistory(append([]string{row}, rows...))
}
