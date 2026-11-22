import 'package:flutter/material.dart';

import '../../core/l10n.dart';

/// Display name + address parsed from an RFC 5322 From/To header value such
/// as `"Example" <news@example.com>` or `news@example.com`.
class MailAddress {
  const MailAddress(this.name, this.email);

  final String name;
  final String email;

  /// Name if present, otherwise the address' local part.
  String get label {
    if (name.isNotEmpty) return name;
    final at = email.indexOf('@');
    return at > 0 ? email.substring(0, at) : email;
  }
}

final _addressPattern = RegExp(r'^(.*?)\s*<([^<>]+)>\s*$');
final _nonWord = RegExp(r'[^\p{L}\p{N}\s]', unicode: true);
final _spaces = RegExp(r'\s+');
final _datePattern = RegExp(
  r'(\d{1,2})\s+([A-Za-z]{3})[a-z]*\s+(\d{2,4})\s+(\d{1,2}):(\d{2})(?::(\d{2}))?\s*([+-]\d{4}|GMT|UTC|UT|Z)?',
);

MailAddress parseMailAddress(String raw) {
  final value = raw.trim();
  final match = _addressPattern.firstMatch(value);
  if (match == null) return MailAddress('', value);
  var name = match.group(1)!.trim();
  if (name.length >= 2 && name.startsWith('"') && name.endsWith('"')) {
    name = name.substring(1, name.length - 1).trim();
  }
  return MailAddress(name, match.group(2)!.trim());
}

/// One or two letters for a sender avatar.
String mailInitials(MailAddress address) {
  final words = address.label
      .replaceAll(_nonWord, ' ')
      .split(_spaces)
      .where((w) => w.isNotEmpty)
      .toList();
  if (words.isEmpty) return '?';
  if (words.length == 1) {
    return words.first.characters.first.toUpperCase();
  }
  return (words[0].characters.first + words[1].characters.first).toUpperCase();
}

// Muted, warm-leaning hues that sit on the charcoal theme without competing
// with the bronze accent used for selection and primary actions.
const _avatarPalette = [
  Color(0xFF7C8FA6),
  Color(0xFF8E7FA8),
  Color(0xFF6FA07B),
  Color(0xFFB0846A),
  Color(0xFF6E9C9F),
  Color(0xFFA0798A),
  Color(0xFF8C9A62),
  Color(0xFF9A8B6E),
];

/// Stable avatar colour for an address.
Color mailAvatarColor(MailAddress address) {
  final key = (address.email.isNotEmpty ? address.email : address.name)
      .toLowerCase();
  var hash = 0;
  for (final unit in key.codeUnits) {
    hash = (hash * 31 + unit) & 0x7fffffff;
  }
  return _avatarPalette[hash % _avatarPalette.length];
}

const _months = {
  'jan': 1,
  'feb': 2,
  'mar': 3,
  'apr': 4,
  'may': 5,
  'jun': 6,
  'jul': 7,
  'aug': 8,
  'sep': 9,
  'oct': 10,
  'nov': 11,
  'dec': 12,
};

/// Parses an RFC 5322 date (`Sun, 22 Nov 2026 20:08:09 +0000 (UTC)`) or an
/// ISO-8601 string into local time. Returns null when unrecognised.
DateTime? parseMailDate(String raw) {
  final value = raw.trim();
  if (value.isEmpty) return null;
  final m = _datePattern.firstMatch(value);
  if (m == null) return DateTime.tryParse(value)?.toLocal();
  final month = _months[m.group(2)!.toLowerCase()];
  if (month == null) return null;
  var year = int.parse(m.group(3)!);
  if (year < 100) year += year < 50 ? 2000 : 1900;
  var utc = DateTime.utc(
    year,
    month,
    int.parse(m.group(1)!),
    int.parse(m.group(4)!),
    int.parse(m.group(5)!),
    int.tryParse(m.group(6) ?? '') ?? 0,
  );
  final zone = m.group(7) ?? '';
  if (zone.length == 5) {
    final sign = zone.startsWith('-') ? -1 : 1;
    final minutes =
        int.parse(zone.substring(1, 3)) * 60 + int.parse(zone.substring(3, 5));
    utc = utc.subtract(Duration(minutes: sign * minutes));
  }
  return utc.toLocal();
}

const _monthNamesTr = [
  'Oca',
  'Şub',
  'Mar',
  'Nis',
  'May',
  'Haz',
  'Tem',
  'Ağu',
  'Eyl',
  'Eki',
  'Kas',
  'Ara',
];
const _monthNamesEn = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
];

String _two(int v) => v.toString().padLeft(2, '0');

String _monthName(int month) =>
    (L10n.locale == MemoLocale.tr ? _monthNamesTr : _monthNamesEn)[month - 1];

/// Compact list timestamp: `20:08` today, `21 Kas` this year, `21.11.2025`
/// otherwise. Falls back to the raw header when it cannot be parsed.
String formatMailListDate(String raw, {DateTime? now}) {
  final date = parseMailDate(raw);
  if (date == null) return raw;
  final today = now ?? DateTime.now();
  if (date.year == today.year &&
      date.month == today.month &&
      date.day == today.day) {
    return '${_two(date.hour)}:${_two(date.minute)}';
  }
  if (date.year == today.year) return '${date.day} ${_monthName(date.month)}';
  return '${_two(date.day)}.${_two(date.month)}.${date.year}';
}

/// Full reader timestamp: `22 Kas 2026, 23:19`.
String formatMailFullDate(String raw) {
  final date = parseMailDate(raw);
  if (date == null) return raw;
  return '${date.day} ${_monthName(date.month)} ${date.year}, '
      '${_two(date.hour)}:${_two(date.minute)}';
}

/// Circular monogram avatar for a sender.
class MailAvatar extends StatelessWidget {
  const MailAvatar({super.key, required this.address, this.size = 32});

  final MailAddress address;
  final double size;

  @override
  Widget build(BuildContext context) {
    final color = mailAvatarColor(address);
    return Container(
      width: size,
      height: size,
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.22),
        shape: BoxShape.circle,
        border: Border.all(color: color.withValues(alpha: 0.45)),
      ),
      child: Text(
        mailInitials(address),
        style: TextStyle(
          fontSize: size * 0.38,
          fontWeight: FontWeight.w700,
          color: Color.lerp(color, Colors.white, 0.35),
        ),
      ),
    );
  }
}
