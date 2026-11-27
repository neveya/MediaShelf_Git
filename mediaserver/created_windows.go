package main

import (
	"os"
	"syscall"
	"time"
)

func fileCreated(st os.FileInfo) time.Time {
	if a, ok := st.Sys().(*syscall.Win32FileAttributeData); ok {
		return time.Unix(0, a.CreationTime.Nanoseconds())
	}
	return st.ModTime()
}
