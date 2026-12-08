package logger

import (
	"archive/zip"
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v2/config"
)

const retention = 30 * 24 * time.Hour

var configuredLogDays atomic.Int64

// The active files and their sealed archives share a single configured budget.
func logBudget() int64 {
	if mb, err := strconv.ParseInt(os.Getenv("VPNUI_LOG_LIMIT_MB"), 10, 64); err == nil && mb >= 8 && mb <= 16384 {
		return mb << 20
	}
	return 500 << 20
}

type rotatingLog struct {
	mu         sync.Mutex
	dir        string
	name       string
	budget     int64
	file       *os.File
	size       int64
	nextPrune  time.Time
	nextRotate time.Time
	dropped    atomic.Int64
}

func (l *rotatingLog) chunkLimit() int64 {
	return min(l.budget/8, 8<<20)
}

func (l *rotatingLog) path() string { return filepath.Join(l.dir, l.name) }

func (l *rotatingLog) open() error {
	if err := os.MkdirAll(l.dir, 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	stat, err := f.Stat()
	if err == nil {
		err = f.Chmod(0o600)
	}
	if err != nil {
		f.Close()
		return err
	}
	l.file, l.size = f, stat.Size()
	l.nextRotate = stat.ModTime().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	if l.size >= l.chunkLimit() || l.size > 0 && time.Now().After(l.nextRotate) {
		err = l.rotate()
	} else {
		err = l.prune(0)
	}
	if err != nil {
		_ = f.Close()
		l.file = nil
	}
	return err
}

func (l *rotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func (l *rotatingLog) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if int64(len(data)) > l.chunkLimit() {
		l.dropped.Add(1)
		return 0, errors.New("log record exceeds file limit")
	}
	if l.file == nil {
		if err := l.open(); err != nil {
			l.dropped.Add(1)
			return 0, err
		}
	}
	if l.size+int64(len(data)) > l.chunkLimit() || l.size > 0 && time.Now().After(l.nextRotate) {
		if err := l.rotate(); err != nil {
			l.dropped.Add(1)
			return 0, err
		}
	}
	if time.Now().After(l.nextPrune) {
		if err := l.prune(l.chunkLimit() - l.size); err != nil {
			l.dropped.Add(1)
			return 0, err
		}
		l.nextPrune = time.Now().Add(time.Hour)
	}
	n, err := l.file.Write(data)
	l.size += int64(n)
	return n, err
}

func (l *rotatingLog) rotate() error {
	l.nextRotate = time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	if err := l.prune(l.budget / 4); err != nil {
		return err
	}
	if l.size > l.budget/2 && l.name != "requests.jsonl" && l.name != logFileName {
		// An unbounded file from a previous installation cannot fit in the budget.
		if err := l.file.Truncate(0); err != nil {
			return err
		}
		l.size = 0
		l.dropped.Add(1)
		return nil
	}
	archive := l.path() + "." + time.Now().UTC().Format("20060102T150405.000000000") + ".zip"
	if err := archiveFile(l.path(), l.name, archive); err != nil {
		return err
	}
	if err := l.file.Truncate(0); err != nil {
		return err
	}
	l.size = 0
	return l.prune(l.chunkLimit())
}

func archiveFile(path, name, archive string) error {
	input, err := os.Open(path)
	if err != nil {
		return err
	}
	defer input.Close()
	file, err := os.OpenFile(archive+".tmp", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	z := zip.NewWriter(file)
	part, err := z.Create(name)
	if err == nil {
		_, err = io.Copy(part, input)
	}
	err = errors.Join(err, z.Close(), file.Sync(), file.Close())
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), archive)
}

func (l *rotatingLog) prune(headroom int64) error {
	paths, err := filepath.Glob(l.path() + ".*.zip")
	if err != nil {
		return err
	}
	sort.Strings(paths)
	total := l.size + headroom
	sizes := make([]int64, len(paths))
	for i, path := range paths {
		stat, err := os.Stat(path)
		if err != nil {
			return err
		}
		sizes[i] = stat.Size()
		total += sizes[i]
	}
	for i, path := range paths {
		stat, err := os.Stat(path)
		if err != nil {
			return err
		}
		if l.name == "requests.jsonl" || l.name == logFileName {
			days := configuredLogDays.Load()
			if days == 0 || !strings.HasSuffix(path, ".sent.zip") || time.Since(stat.ModTime()) < time.Duration(days)*24*time.Hour {
				continue
			}
		} else if total <= l.budget && time.Since(stat.ModTime()) < retention {
			continue
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		if total > l.budget {
			l.dropped.Add(1)
		}
		total -= sizes[i]
	}
	return nil
}

type RequestEvent struct {
	StartedAt *time.Time `json:"startedAt,omitempty"`
	DurationMS *float64 `json:"durationMs,omitempty"`
	Detail *RequestDetail `json:"detail,omitempty"`
	At      time.Time `json:"at"`
	ID      string    `json:"id"`
	Method  string    `json:"method"`
	Route   string    `json:"route"`
	Actor   int       `json:"actor,omitempty"`
	IP      string    `json:"ip,omitempty"`
	HTTP    int       `json:"http"`
	Success *bool     `json:"success,omitempty"`
}

// RequestDetail contains bounded, sanitized diagnostics, never raw credentials.
type RequestDetail struct {
	RequestType string `json:"requestType,omitempty"`
	ResponseType string `json:"responseType,omitempty"`
	Query any `json:"query,omitempty"`
	Params any `json:"params,omitempty"`
	Request any `json:"request,omitempty"`
	Response any `json:"response,omitempty"`
	RequestBytes int64 `json:"requestBytes"`
	ResponseBytes int64 `json:"responseBytes"`
	FirstWriteMS *float64 `json:"firstWriteMs,omitempty"`
	RequestTruncated bool `json:"requestTruncated,omitempty"`
	ResponseTruncated bool `json:"responseTruncated,omitempty"`
	WriteError bool `json:"writeError,omitempty"`
	ContextCanceled bool `json:"contextCanceled,omitempty"`
}

var auditOnce sync.Once
var requestLog *rotatingLog

func apiLog() *rotatingLog {
	auditOnce.Do(func() {
		requestLog = &rotatingLog{dir: config.GetLogFolder(), name: "requests.jsonl", budget: logBudget() / 2}
	})
	return requestLog
}

func RecordRequest(event RequestEvent) {
	data, err := json.Marshal(event)
	if err == nil {
		_, _ = apiLog().Write(append(data, '\n'))
	}
}

func DroppedRequestArchives() int64 { return apiLog().dropped.Load() }

// RequestEvents returns the newest matching rows without retaining every row in memory.
func RequestEvents(match func(RequestEvent) bool) ([]RequestEvent, error) {
	l := apiLog()
	l.mu.Lock()
	defer l.mu.Unlock()
	var rows []RequestEvent
	read := func(reader io.Reader) error {
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 64<<10), 1<<20)
		for scanner.Scan() {
			var event RequestEvent
			if json.Unmarshal(scanner.Bytes(), &event) == nil && match(event) {
				if len(rows) == 200 {
					copy(rows, rows[1:])
					rows = rows[:199]
				}
				rows = append(rows, event)
			}
		}
		return scanner.Err()
	}
	paths, err := filepath.Glob(l.path() + ".*.zip")
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	for _, path := range paths {
		reader, err := zip.OpenReader(path)
		if err != nil {
			return nil, err
		}
		for _, file := range reader.File {
			if file.Name != l.name {
				continue
			}
			input, err := file.Open()
			if err == nil {
				err = read(input)
				input.Close()
			}
			if err != nil {
				reader.Close()
				return nil, err
			}
		}
		reader.Close()
	}
	input, err := os.Open(l.path())
	if errors.Is(err, os.ErrNotExist) {
		return rows, nil
	}
	if err != nil {
		return nil, err
	}
	defer input.Close()
	err = read(input)
	return rows, err
}

// RequestArchives returns only sealed structured logs. Technical logs from an
// older deployment never enter the delivery queue.
func RequestArchives() ([]string, error) {
	l := apiLog()
	l.mu.Lock()
	defer l.mu.Unlock()
	return filepath.Glob(l.path() + ".*.zip")
}

type RecoveryLog struct {
	Source, Path string
	Modified     time.Time
}

// Copy active files under the writer lock. Sealed archives are immutable.
func SnapshotRecoveryLogs(dir string) ([]RecoveryLog, error) {
	var files []RecoveryLog
	for _, l := range []*rotatingLog{apiLog(), logFile} {
		if l == nil {
			continue
		}
		items, err := l.snapshotLogs(dir)
		if err != nil {
			return nil, err
		}
		files = append(files, items...)
	}
	return files, nil
}

func (l *rotatingLog) snapshotLogs(dir string) ([]RecoveryLog, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	archives, err := filepath.Glob(l.path() + ".*.zip")
	if err != nil {
		return nil, err
	}
	var files []RecoveryLog
	for _, p := range append(archives, l.path()) {
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("unexpected log file type")
		}
		target := filepath.Join(dir, filepath.Base(p))
		if p == l.path() || os.Link(p, target) != nil {
			input, err := os.Open(p)
			if err != nil {
				return nil, err
			}
			output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				input.Close()
				return nil, err
			}
			_, err = io.Copy(output, input)
			if err = errors.Join(err, input.Close(), output.Close()); err != nil {
				return nil, err
			}
		}
		files = append(files, RecoveryLog{Source: target, Path: p, Modified: info.ModTime()})
	}
	return files, nil
}

func MarkBackupLogSent(path string) error {
	if logFile != nil && strings.HasPrefix(path, logFile.path()+".") {
		return markLogSent(logFile, path)
	}
	return MarkRequestArchiveSent(path)
}
func MarkRequestArchiveSent(path string) error { return markLogSent(apiLog(), path) }
func markLogSent(l *rotatingLog, path string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if filepath.Dir(path) != l.dir || !strings.HasPrefix(path, l.path()+".") ||
		!strings.HasSuffix(path, ".zip") || strings.HasSuffix(path, ".sent.zip") {
		return errors.New("invalid request archive path")
	}
	return os.Rename(path, strings.TrimSuffix(path, ".zip")+".sent.zip")
}

// MaintainRecoveryLogs also seals a quiet log at the day boundary.
func MaintainRecoveryLogs(days int) error {
	configuredLogDays.Store(int64(days))
	request := apiLog()
	for _, l := range []*rotatingLog{request, logFile} {
		if l == nil {
			continue
		}
		l.mu.Lock()
		var err error
		if l.file == nil {
			err = l.open()
		} else if l.size > 0 && time.Now().After(l.nextRotate) {
			err = l.rotate()
		}
		if err == nil {
			err = l.prune(0)
		}
		l.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}
