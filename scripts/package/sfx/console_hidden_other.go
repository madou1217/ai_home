//go:build !windows

package main

import "syscall"

func hiddenProcessAttr() *syscall.SysProcAttr { return nil }
