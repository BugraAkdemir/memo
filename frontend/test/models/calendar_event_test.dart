import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/calendar_event.dart';
import 'package:memo_flutter/models/due_reminder.dart';

void main() {
  test('a time is written with the distance of this device from UTC', () {
    final t = DateTime(2026, 12, 24, 14, 30);
    final written = isoWithOffset(t);
    expect(written, matches(RegExp(r'^2026-12-24T14:30:00[+-]\d\d:\d\d$')));
    expect(DateTime.parse(written).isAtSameMomentAs(t), isTrue);
    expect(isoWithOffset(t.toUtc()), written);
  });

  test('one date of a repeating event is read and written back', () {
    final e = CalendarEvent.fromJson({
      'id': 's1@1798441200',
      'series_id': 's1',
      'title': 'Piano',
      'start_time': isoWithOffset(DateTime(2026, 12, 28, 10)),
      'end_time': isoWithOffset(DateTime(2026, 12, 28, 11)),
      'description': 'Bring the book',
      'repeat': {'freq': 'weekly', 'interval': 1, 'days': [1, 3], 'until': '2027-06-30'},
    });
    expect(e.start, DateTime(2026, 12, 28, 10));
    expect(e.whenText, '28 ${L10n.t('month_december')} 2026 · 10:00 – 11:00');
    expect(
      e.repeat!.text,
      L10n.t('repeat_until', {
        'repeat': '${L10n.t('day_short_mon')}, ${L10n.t('day_short_wed')}',
        'date': '30 ${L10n.t('month_june')} 2027',
      }),
    );
    final json = e.toJson();
    expect(json['repeat'], {'freq': 'weekly', 'interval': 1, 'days': [1, 3], 'until': '2027-06-30'});
    expect(json['all_day'], false);
    expect(DateTime.parse(json['end_time'] as String).toLocal(), DateTime(2026, 12, 28, 11));
  });

  test('an all-day event stays on its day wherever the backend is', () {
    final e = CalendarEvent.fromJson({
      'id': 'b1',
      'title': 'Holiday',
      'all_day': true,
      'start_time': '2026-12-25T00:00:00+13:00',
      'end_time': '2026-12-27T00:00:00+13:00',
    });
    expect(e.start, DateTime(2026, 12, 25));
    expect(e.lastDay, DateTime(2026, 12, 26));
    expect(
      [for (var d = 24; d <= 27; d++) e.isOn(DateTime(2026, 12, d))],
      [false, true, true, false],
    );
  });

  test('a repeat or time nobody understands is not made up', () {
    expect(EventRepeat.fromJson({'freq': 'sometimes'}), isNull);
    expect(const EventRepeat(freq: 'weekly', interval: 2, days: [1]).text,
        '${L10n.t('repeat_n_weekly', {'n': '2'})} (${L10n.t('day_short_mon')})');
    final e = CalendarEvent.fromJson({'id': 'x', 'title': 'x', 'start_time': 'soon'});
    expect(e.hasInvalidDate, isTrue);
    expect(EventDraft.fromJson({'title': 'dentist'}).start, isNull);
  });

  test('the reminder of an all-day event says today, not how long ago midnight was', () {
    final r = DueReminder.fromJson({
      'id': 'b1',
      'title': 'Birthday',
      'start_time': '2026-12-25T00:00:00Z',
      'minutes_left': -540,
      'all_day': true,
    })!;
    expect(r.when, L10n.t('reminder_today'));
  });
}
