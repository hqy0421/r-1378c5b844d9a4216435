package search

import (
	"io"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/jetstack/version-checker/pkg/cache"
)

func testLogger() *logrus.Entry {
	logger := logrus.New()
	logger.SetOutput(io.Discard)
	return logger.WithField("test", "search")
}

func newCacheForTest(log *logrus.Entry, timeout time.Duration, handler cache.Handler) *cache.Cache {
	return cache.New(log, timeout, handler)
}
