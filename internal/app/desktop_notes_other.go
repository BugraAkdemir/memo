//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import "context"

// followDeskNotes is for the Memo of an operating system, which exists on Linux.
func (a *App) followDeskNotes(context.Context) {}
