// Copyright 2026 Paralux AI, Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package main

import "syscall"

func init() { inputFlags |= syscall.O_NONBLOCK }
