// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux

package webserver

import "net"

func madeByAnother(net.Conn) bool { return false }
