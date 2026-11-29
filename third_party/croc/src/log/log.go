package log

import (
	"io"
	"sync"

	logger "github.com/schollz/logger"
)

var mu sync.Mutex

func SetLevel(level string) {
	mu.Lock()
	defer mu.Unlock()
	logger.SetLevel(level)
}

func SetOutput(w io.Writer) {
	mu.Lock()
	defer mu.Unlock()
	logger.SetOutput(w)
}

func Trace(args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Trace(args...)
}

func Tracef(format string, args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Tracef(format, args...)
}

func Debug(args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Debug(args...)
}

func Debugf(format string, args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Debugf(format, args...)
}

func Info(args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Info(args...)
}

func Infof(format string, args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Infof(format, args...)
}

func Warn(args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Warn(args...)
}

func Warnf(format string, args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Warnf(format, args...)
}

func Error(args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Error(args...)
}

func Errorf(format string, args ...interface{}) {
	mu.Lock()
	defer mu.Unlock()
	logger.Errorf(format, args...)
}
