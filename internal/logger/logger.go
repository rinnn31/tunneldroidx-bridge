package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type CustomFormatHandler struct {
	opts   slog.HandlerOptions
	writer io.Writer
	mu     *sync.Mutex
	onLog  func(line string)
}

func NewCustomFormatHandler(w io.Writer, opts slog.HandlerOptions, onLog func(line string)) *CustomFormatHandler {
	return &CustomFormatHandler{
		opts:   opts,
		writer: w,
		mu:     &sync.Mutex{},
		onLog:  onLog,
	}
}

func (h *CustomFormatHandler) Enabled(_ context.Context, level slog.Level) bool {
	minLevel := slog.LevelInfo
	if h.opts.Level != nil {
		minLevel = h.opts.Level.Level()
	}
	return level >= minLevel
}

func (h *CustomFormatHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	timeStr := r.Time.Format("2006-01-02 15:04:05.000")

	line := fmt.Sprintf("[%s][%s] %s\n", timeStr, r.Level.String(), r.Message)
	_, err := h.writer.Write([]byte(line))

	if h.onLog != nil {
		h.onLog(line)
	}

	return err
}

func (h *CustomFormatHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return h
}

func (h *CustomFormatHandler) WithGroup(name string) slog.Handler {
	return &CustomFormatHandler{
		opts:   h.opts,
		writer: h.writer,
		mu:     h.mu,
	}
}

func InitSlogLogger(level slog.Level, logDir string, onLog func(line string)) (func(), error) {
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, err
	}

	now := time.Now()
	filePath := filepath.Join(logDir, fmt.Sprintf("log_%s.txt", now.Format("2006-01-02_15-04-05")))
	file, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
	}

	multi := io.MultiWriter(os.Stdout, file)
	handler := NewCustomFormatHandler(multi, slog.HandlerOptions{Level: level}, onLog)
	slog.SetDefault(slog.New(handler))

	return func() {
		_ = file.Sync()
		_ = file.Close()
	}, nil
}
