//go:build windows

package applog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"thinkbook-tools/internal/winreg"
)

const (
	// DefaultMaxBytes 单个日志文件体积上限（1 MB）。
	DefaultMaxBytes int64 = 1 << 20
	// DefaultMaxFiles 最多保留的日志文件数（含当前 app.log 与历史轮转 app.log.1 / app.log.2）。
	DefaultMaxFiles = 3

	logFileName = "app.log"
	logRegPath  = `Software\ThinkBookTools\Log`
	logEnvLevel = "THINKBOOK_TOOLS_LOG_LEVEL"
)

// Level 表示日志输出级别。
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
	LevelFatal
)

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	case LevelFatal:
		return "fatal"
	default:
		return "info"
	}
}

func (l Level) tag() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelInfo:
		return "INFO "
	case LevelWarn:
		return "WARN "
	case LevelError:
		return "ERROR"
	case LevelFatal:
		return "FATAL"
	default:
		return "INFO "
	}
}

// ParseLevel 将字符串解析为日志级别（支持 debug/info/warn/warning/error）。
func ParseLevel(s string) (Level, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug, true
	case "info":
		return LevelInfo, true
	case "warn", "warning":
		return LevelWarn, true
	case "error":
		return LevelError, true
	default:
		return LevelInfo, false
	}
}

// DefaultDir 返回默认日志目录（%APPDATA%\ThinkBookTools\logs）。
func DefaultDir() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		dir = os.Getenv("LOCALAPPDATA")
	}
	if dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "ThinkBookTools", "logs")
}

// DefaultPath 返回当前活动日志文件的完整路径。
func DefaultPath() string {
	return filepath.Join(DefaultDir(), logFileName)
}

// LoadConfiguredLevel 从环境变量与注册表加载生效的日志级别（默认 INFO）。
func LoadConfiguredLevel() Level {
	if env := strings.TrimSpace(os.Getenv(logEnvLevel)); env != "" {
		if lv, ok := ParseLevel(env); ok {
			return lv
		}
	}
	key, err := winreg.Open(winreg.CurrentUser, logRegPath, false)
	if err != nil {
		return LevelInfo
	}
	defer key.Close()
	if v, ok := key.GetDWORD("Level"); ok {
		lv := Level(v)
		if lv >= LevelDebug && lv <= LevelError {
			return lv
		}
	}
	return LevelInfo
}

// SaveConfiguredLevel 将日志级别持久化到注册表。
func SaveConfiguredLevel(lv Level) error {
	if lv < LevelDebug || lv > LevelError {
		lv = LevelInfo
	}
	key, err := winreg.Create(winreg.CurrentUser, logRegPath, true)
	if err != nil {
		return fmt.Errorf("保存日志级别失败: %w", err)
	}
	defer key.Close()
	return key.SetDWORD("Level", uint32(lv))
}

type throttleEntry struct {
	lastAt     time.Time
	suppressed int
}

// Logger 是线程安全、支持按大小自动轮转的轻量文件日志器。
type Logger struct {
	mu           sync.Mutex
	dir          string
	path         string
	level        Level
	maxBytes     int64
	maxFiles     int
	crashCapture bool

	file      *os.File
	curSize   int64
	throttled map[string]*throttleEntry
}

// New 创建指向指定目录的日志器。
func New(dir string, level Level, maxBytes int64, maxFiles int) *Logger {
	if dir == "" {
		dir = DefaultDir()
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	return &Logger{
		dir:       dir,
		path:      filepath.Join(dir, logFileName),
		level:     level,
		maxBytes:  maxBytes,
		maxFiles:  maxFiles,
		throttled: make(map[string]*throttleEntry),
	}
}

func (l *Logger) Path() string {
	return l.path
}

func (l *Logger) Dir() string {
	return l.dir
}

func (l *Logger) Level() Level {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.level
}

func (l *Logger) SetLevel(lv Level) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.level = lv
}

// EnableCrashOutput 启用 Go 1.23+ 运行时致命崩溃自动写入当前日志文件。
func (l *Logger) EnableCrashOutput() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.crashCapture = true
	if err := l.ensureOpenLocked(); err == nil && l.file != nil {
		attachCrashOutput(l.file)
	}
}

// Close 刷盘并关闭当前日志文件句柄。
func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Sync()
		_ = l.file.Close()
		l.file = nil
		l.curSize = 0
	}
}

// Clear 关闭句柄并删除活动日志及所有轮转文件。
func (l *Logger) Clear() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
		l.curSize = 0
	}
	var firstErr error
	remove := func(p string) {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	remove(l.path)
	for i := 1; i < l.maxFiles+2; i++ {
		remove(fmt.Sprintf("%s.%d", l.path, i))
	}
	return firstErr
}

func (l *Logger) ensureOpenLocked() error {
	if l.file != nil {
		return nil
	}
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	var size int64
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	l.file = f
	l.curSize = size
	if l.crashCapture {
		attachCrashOutput(f)
	}
	return nil
}

func (l *Logger) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Sync()
		_ = l.file.Close()
		l.file = nil
		l.curSize = 0
	}
	if l.maxFiles <= 1 {
		_ = os.Remove(l.path)
		return l.ensureOpenLocked()
	}
	// 移除最老的历史文件 app.log.<maxFiles-1>
	oldest := fmt.Sprintf("%s.%d", l.path, l.maxFiles-1)
	_ = os.Remove(oldest)

	// 依次顺移 app.log.(i-1) -> app.log.i
	for i := l.maxFiles - 1; i >= 2; i-- {
		src := fmt.Sprintf("%s.%d", l.path, i-1)
		dst := fmt.Sprintf("%s.%d", l.path, i)
		_ = os.Remove(dst)
		_ = os.Rename(src, dst)
	}
	dst1 := fmt.Sprintf("%s.1", l.path)
	_ = os.Remove(dst1)
	_ = os.Rename(l.path, dst1)

	return l.ensureOpenLocked()
}

func (l *Logger) writeLineLocked(now time.Time, lv Level, module, msg string, syncNow bool) {
	if err := l.ensureOpenLocked(); err != nil {
		return
	}
	// 保持单行整洁（FATAL 堆栈允许多行，其他级别将换行替换为空格）
	if lv != LevelFatal {
		msg = strings.ReplaceAll(msg, "\r\n", " ")
		msg = strings.ReplaceAll(msg, "\n", " ")
	}
	line := fmt.Sprintf("%s [%s] [%s] %s\n", now.Format("2006-01-02 15:04:05.000"), lv.tag(), module, msg)
	if l.curSize > 0 && l.curSize+int64(len(line)) > l.maxBytes {
		if err := l.rotateLocked(); err != nil {
			return
		}
	}
	n, err := l.file.WriteString(line)
	if err != nil {
		// 文件句柄失效时关闭以便下次重试打开，静默忽略写盘错误
		_ = l.file.Close()
		l.file = nil
		l.curSize = 0
		return
	}
	l.curSize += int64(n)
	if syncNow {
		_ = l.file.Sync()
	}
}

// Log 按级别记录一条日志。
func (l *Logger) Log(lv Level, module, format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if lv < l.level && lv != LevelFatal {
		return
	}
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	l.writeLineLocked(time.Now(), lv, module, msg, lv >= LevelError)
}

// LogThrottled 对同一错误 key 进行节流，避免硬件或驱动持续异常时刷屏。
func (l *Logger) LogThrottled(key string, minInterval time.Duration, lv Level, module, format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if lv < l.level && lv != LevelFatal {
		return
	}
	now := time.Now()
	ent, ok := l.throttled[key]
	if ok && now.Sub(ent.lastAt) < minInterval {
		ent.suppressed++
		return
	}
	suppressed := 0
	if ok {
		suppressed = ent.suppressed
		ent.lastAt = now
		ent.suppressed = 0
	} else {
		l.throttled[key] = &throttleEntry{lastAt: now}
	}
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	if suppressed > 0 {
		msg = fmt.Sprintf("%s (suppressed %d similar events)", msg, suppressed)
	}
	l.writeLineLocked(now, lv, module, msg, lv >= LevelError)
}

// WriteFatal 记录未捕获 panic 现场与调用栈，始终写入并立即刷盘。
func (l *Logger) WriteFatal(source string, recovered any, stack []byte) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	msg := fmt.Sprintf("source=%s panic=%v\n%s", source, recovered, strings.TrimRight(string(stack), "\r\n"))
	l.writeLineLocked(time.Now(), LevelFatal, "panic", msg, true)
}

// ReadTail 读取日志文件最后 n 行（n <= 0 时默认 50 行）。
func ReadTail(path string, n int) ([]string, error) {
	if n <= 0 {
		n = 50
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimRight(data, "\r\n")
	if len(data) == 0 {
		return nil, nil
	}
	rawLines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(rawLines) > n {
		rawLines = rawLines[len(rawLines)-n:]
	}
	return rawLines, nil
}

// ---------- 包级默认日志实例 ----------

var (
	defaultOnce   sync.Once
	defaultLogger *Logger
)

// Default 返回全局默认日志器（首次调用时从注册表/环境变量加载级别）。
func Default() *Logger {
	defaultOnce.Do(func() {
		defaultLogger = New(DefaultDir(), LoadConfiguredLevel(), DefaultMaxBytes, DefaultMaxFiles)
	})
	return defaultLogger
}

// Init 初始化默认日志器，并启用 Go 1.23+ 运行时致命崩溃自动落盘。
func Init() *Logger {
	l := Default()
	l.EnableCrashOutput()
	return l
}

// Close 关闭默认日志器。
func Close() {
	if defaultLogger != nil {
		defaultLogger.Close()
	}
}

func Debugf(module, format string, args ...any) {
	Default().Log(LevelDebug, module, format, args...)
}

func Infof(module, format string, args ...any) {
	Default().Log(LevelInfo, module, format, args...)
}

func Warnf(module, format string, args ...any) {
	Default().Log(LevelWarn, module, format, args...)
}

func Errorf(module, format string, args ...any) {
	Default().Log(LevelError, module, format, args...)
}

func Throttledf(key string, minInterval time.Duration, lv Level, module, format string, args ...any) {
	Default().LogThrottled(key, minInterval, lv, module, format, args...)
}

func WriteFatal(source string, recovered any, stack []byte) {
	Default().WriteFatal(source, recovered, stack)
}
