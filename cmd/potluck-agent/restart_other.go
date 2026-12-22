//go:build !linux

package main

import "github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agent/osx"

func restartExec(exe string) error { return osx.ErrUnsupported }
