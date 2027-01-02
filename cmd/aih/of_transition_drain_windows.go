//go:build windows

package main

import "io"

func ofStartTransitionDrain(_ io.Reader, _ func()) {}

func ofStopTransitionDrain() {}
