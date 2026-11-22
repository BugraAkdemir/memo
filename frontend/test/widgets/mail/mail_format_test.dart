import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/widgets/mail/mail_format.dart';

void main() {
  tearDown(() => L10n.setLocale(MemoLocale.en));

  test('parses quoted, bare and unquoted sender headers', () {
    final quoted = parseMailAddress('"Kariyer.net" <aday@e.kariyer.net>');
    expect(quoted.name, 'Kariyer.net');
    expect(quoted.email, 'aday@e.kariyer.net');
    expect(
      parseMailAddress('Cassie from Devpost <c@devpost.com>').label,
      'Cassie from Devpost',
    );
    final bare = parseMailAddress('news@example.com');
    expect(bare.name, isEmpty);
    expect(bare.label, 'news');
    expect(mailInitials(quoted), 'KN');
    expect(mailInitials(parseMailAddress('İlker Şahin <i@x.tr>')), 'İŞ');
    expect(mailInitials(parseMailAddress('')), '?');
    expect(mailAvatarColor(quoted), mailAvatarColor(quoted));
  });

  test('parses RFC 5322 dates with offsets into local time', () {
    final d = parseMailDate('Sun, 22 Nov 2026 20:08:09 +0300 (TRT)')!;
    expect(d.toUtc(), DateTime.utc(2026, 11, 22, 17, 8, 9));
    expect(
      parseMailDate('22 Nov 2026 07:01:23 -0500')!.toUtc(),
      DateTime.utc(2026, 11, 22, 12, 1, 23),
    );
    expect(
      parseMailDate('Sat, 21 Nov 2026 14:27:39 GMT')!.toUtc(),
      DateTime.utc(2026, 11, 21, 14, 27, 39),
    );
    expect(parseMailDate('2026-11-22T10:00:00Z')!.toUtc().hour, 10);
    expect(parseMailDate('garbage'), isNull);
  });

  test('list dates: time today, day+month this year, full date otherwise', () {
    L10n.setLocale(MemoLocale.tr);
    final now = DateTime(2026, 11, 22, 23, 0);
    String fmt(DateTime local) =>
        formatMailListDate('${local.toUtc().toIso8601String()}', now: now);
    expect(fmt(DateTime(2026, 11, 22, 9, 5)), '09:05');
    expect(fmt(DateTime(2026, 11, 21, 9, 5)), '21 Kas');
    expect(fmt(DateTime(2025, 2, 3, 9, 5)), '03.02.2025');
    L10n.setLocale(MemoLocale.en);
    expect(fmt(DateTime(2026, 8, 1, 9, 5)), '1 Aug');
    expect(formatMailListDate('not a date'), 'not a date');
    expect(
      formatMailFullDate(
        DateTime(2026, 11, 22, 23, 19).toUtc().toIso8601String(),
      ),
      '22 Nov 2026, 23:19',
    );
  });
}
