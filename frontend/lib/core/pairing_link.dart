/// The link behind "Use Memo on your phone": the address of a Memo in the home
/// network, and the device token this phone signs in with. Opened by a phone's
/// camera it leads to Memo in the browser; the phone app takes it pasted.
///
/// The token travels in the part after '#', which a browser never sends to a
/// server, so it does not end up in any log.
class PairingLink {
  final String address;

  /// '' when the server signs people in with a user name and password.
  final String token;
  const PairingLink(this.address, [this.token = '']);

  static const _marker = '#pair=';
  static final _token = RegExp(r'^[A-Za-z0-9._-]+$');

  /// Reads what a person pasted or a browser was opened with. Anything that is
  /// not such a link is an address as it always was.
  factory PairingLink.parse(String text) {
    final trimmed = text.trim();
    final at = trimmed.indexOf(_marker);
    if (at < 0) return PairingLink(trimmed);
    final address = trimmed.substring(0, at).replaceAll(RegExp(r'/+$'), '');
    final token = trimmed.substring(at + _marker.length);
    return PairingLink(address, _token.hasMatch(token) ? token : '');
  }

  @override
  String toString() => token.isEmpty ? address : '$address/$_marker$token';
}

/// The addresses out of a remote-access status that a phone in the same Wi-Fi
/// can open: this computer's own IPv4 addresses, the usual home networks
/// first. Tunnel names and Tailscale's 100.64.0.0/10 are left out.
List<String> homeNetworkAddresses(Iterable<String> addresses) {
  int rank(List<int> ip) {
    if (ip[0] == 192 && ip[1] == 168) return 0;
    if (ip[0] == 10) return 1;
    if (ip[0] == 172 && ip[1] >= 16 && ip[1] < 32) return 2;
    return 3;
  }

  final found = <(int, String)>[];
  for (final address in addresses) {
    final uri = Uri.tryParse(address);
    if (uri == null || uri.scheme != 'http') continue;
    final ip = [
      for (final part in uri.host.split('.')) int.tryParse(part) ?? -1,
    ];
    if (ip.length != 4 || ip.any((n) => n < 0 || n > 255)) continue;
    final tailnet = ip[0] == 100 && ip[1] >= 64 && ip[1] < 128;
    if (ip[0] == 127 || tailnet) continue;
    found.add((rank(ip), address));
  }
  return [
    for (var r = 0; r < 4; r++)
      for (final (rank, address) in found)
        if (rank == r) address,
  ];
}
