//go:build windows

package main

import "os/exec"

const tmuxExecModeEnv = "AIH_TMUX_EXEC"

func canExecTmuxClient(commandRuntime, string) bool { return false }
func execTmuxClient(*exec.Cmd) error                { return nil }
func tmuxHasAttachedClient(string, string) bool     { return false }
func waitForPaneDismiss(string, string)             {}
