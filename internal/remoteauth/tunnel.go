// SPDX-License-Identifier: AGPL-3.0-or-later

package remoteauth

// TunnelHeader marks every request that reached the web server through a
// tunnel Memo itself opened. internal/tunnel sets it on the way in (after the
// client's own headers were read, so a visitor cannot strip it) and
// internal/webserver treats its presence as "this did not come from this
// computer", whatever address the connection has. Sending it yourself only
// takes trust away, so it needs no protection against being forged.
const TunnelHeader = "X-Memo-Tunnel"
