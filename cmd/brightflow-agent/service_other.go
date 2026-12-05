//go:build !windows

package main

import "context"

// runAsService is only needed on Windows; systemd and launchd run the agent
// as an ordinary process.
func runAsService(func(context.Context) error) bool { return false }
