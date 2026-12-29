//go:build !darwin && !linux

package adapters

import (
	"os"
	"time"
)

func birthTime(info os.FileInfo) time.Time { return info.ModTime().UTC() }
