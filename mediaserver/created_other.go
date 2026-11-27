//go:build !windows

package main

import (
	"os"
	"time"
)

func fileCreated(st os.FileInfo) time.Time { return st.ModTime() }
