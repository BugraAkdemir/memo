import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/calendar_reminders.dart';

void main() {
  final now = DateTime.utc(2026, 10, 12, 10);
  final event = CalendarReminder(
    'one',
    'old title',
    now.add(const Duration(hours: 2)),
  );
  test(
    'deletes out-of-band alarms including alarms from a previous launch',
    () async {
      final pending = {'one', 'removed-on-server'};
      final cancelled = <String>[];
      final armed = <String>[];
      final r = CalendarReminderReconciler(
        pending: () async => pending,
        cancel: (id) async {
          cancelled.add(id);
        },
        schedule: (e, _) async {
          armed.add(e.id);
        },
      );
      await r.sync([event], 30, now);
      expect(cancelled, ['removed-on-server']);
      expect(armed, ['one']);
      await r.sync([], 30, now);
      expect(cancelled, contains('one'));
    },
  );
  test(
    'title, time and lead changes rearm; identical snapshot does not',
    () async {
      var count = 0;
      final r = CalendarReminderReconciler(
        pending: () async => {},
        cancel: (_) async {},
        schedule: (_, _) async {
          count++;
        },
      );
      await r.sync([event], 30, now);
      await r.sync([event], 30, now);
      expect(count, 1);
      await r.sync(
        [CalendarReminder('one', 'new title', event.startUtc)],
        30,
        now,
      );
      expect(count, 2);
      await r.sync(
        [
          CalendarReminder(
            'one',
            'new title',
            event.startUtc.add(const Duration(hours: 1)),
          ),
        ],
        30,
        now,
      );
      expect(count, 3);
      await r.sync([event], 60, now);
      expect(count, 4);
    },
  );
  test('an event inside the lead time is armed for its start, once', () async {
    final armed = <int>[];
    final r = CalendarReminderReconciler(
      pending: () async => {},
      cancel: (_) async {},
      schedule: (_, minutes) async => armed.add(minutes),
    );
    final soon = CalendarReminder.fromJson({
      'id': 'mum',
      'title': 'Call mum',
      'start_time': now.add(const Duration(minutes: 20)).toIso8601String(),
      'created_at': now.toIso8601String(),
    })!;
    await r.sync([soon, event], 30, now);
    expect(armed, [0, 30]);
    await r.sync([soon, event], 30, now.add(const Duration(minutes: 5)));
    expect(armed, [0, 30], reason: 'a resync must not arm it again');
  });
  test('an all-day event rings in the morning of its day', () async {
    final e = CalendarReminder.fromJson({
      'id': 'birthday',
      'title': 'Birthday',
      'start_time': '2026-10-13T00:00:00+13:00',
      'all_day': true,
    })!;
    expect(e.startUtc, DateTime(2026, 10, 13, 9).toUtc());
    final armed = <int>[];
    final r = CalendarReminderReconciler(
      pending: () async => {},
      cancel: (_) async {},
      schedule: (_, minutes) async => armed.add(minutes),
    );
    await r.sync([e], 30, now.subtract(const Duration(days: 1)));
    expect(armed, [0], reason: 'the lead time is not for whole days');
  });
  test('only the next ones are armed, the phone has a limit', () async {
    final armed = <String>{};
    final r = CalendarReminderReconciler(
      pending: () async => {},
      cancel: (_) async {},
      schedule: (e, _) async => armed.add(e.id),
    );
    final events = [
      for (var i = 100; i > 0; i--)
        CalendarReminder('d$i', 'daily', now.add(Duration(days: i))),
    ];
    await r.sync(events, 30, now);
    expect(armed, hasLength(CalendarReminderReconciler.maxArmed));
    expect(armed, containsAll(['d1', 'd60']));
    expect(armed, isNot(contains('d61')));
  });
  test('failed platform operation does not commit fingerprint', () async {
    var fail = true;
    var count = 0;
    final r = CalendarReminderReconciler(
      pending: () async => {},
      cancel: (_) async {},
      schedule: (_, _) async {
        count++;
        if (fail) throw StateError('platform unavailable');
      },
    );
    await expectLater(r.sync([event], 30, now), throwsStateError);
    fail = false;
    await r.sync([event], 30, now);
    expect(count, 2);
  });
  test('invalid dates ignored and elapsed reminders cancelled', () async {
    expect(
      CalendarReminder.fromJson({
        'id': 'one',
        'title': 'bad',
        'start_time': 'no date',
      }),
      isNull,
    );
    final cancelled = <String>[];
    var count = 0;
    final r = CalendarReminderReconciler(
      pending: () async => {'one'},
      cancel: (id) async {
        cancelled.add(id);
      },
      schedule: (_, _) async {
        count++;
      },
    );
    await r.sync([event], 30, now.add(const Duration(hours: 3)));
    expect(count, 0);
    expect(cancelled, ['one']);
  });
}
