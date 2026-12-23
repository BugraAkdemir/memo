import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/notification_service.dart';

/// Covers the parts of the reminder logic that do not need a device.
///
/// The plugin itself cannot be exercised off one — every method early-returns
/// while uninitialized, and init() only runs where notifications are
/// supported — which is exactly why the scheduling decision and the id
/// banding are pure, static and public rather than buried inside
/// scheduleReminder.
void main() {
  group('reminderId', () {
    test('lands inside the reserved band', () {
      // The band exists so a reminder can be cancelled later without having
      // stored its id anywhere; drifting out of it would collide with any
      // other notification this app ever shows.
      for (final id in ['abc', 'event-1', '', 'çok-uzun-bir-etkinlik-kimliği']) {
        final value = NotificationService.reminderId(id);
        expect(value, greaterThanOrEqualTo(100000));
        expect(value, lessThan(100000 + 0x8000));
      }
    });

    test('is stable for the same event id', () {
      expect(
        NotificationService.reminderId('event-42'),
        NotificationService.reminderId('event-42'),
      );
    });

    test('differs between two different event ids', () {
      expect(
        NotificationService.reminderId('event-1'),
        isNot(NotificationService.reminderId('event-2')),
      );
    });
  });

  group('fireTimeUtc', () {
    test('is the lead time before the start, in UTC', () {
      final start = DateTime.utc(2026, 9, 26, 12, 0);
      expect(
        NotificationService.fireTimeUtc(startUtc: start, leadMinutes: 30),
        DateTime.utc(2026, 9, 26, 11, 30),
      );
    });

    test('converts a local start time rather than trusting its fields', () {
      final localStart = DateTime(2026, 9, 26, 12, 0);
      expect(
        NotificationService.fireTimeUtc(startUtc: localStart, leadMinutes: 0),
        localStart.toUtc(),
      );
    });

    test('a zero lead means "at the start"', () {
      final start = DateTime.utc(2026, 9, 26, 12, 0);
      expect(
        NotificationService.fireTimeUtc(startUtc: start, leadMinutes: 0),
        start,
      );
    });
  });

  group('minutesBeforeFor', () {
    final now = DateTime.utc(2026, 9, 26, 12, 0);
    int? at(DateTime start, {int lead = 30, DateTime? clock, DateTime? created}) =>
        NotificationService.minutesBeforeFor(
          startUtc: start,
          leadMinutes: lead,
          nowUtc: clock ?? now,
          createdUtc: created,
        );

    test('the lead time while the reminder instant is still ahead', () {
      expect(at(DateTime.utc(2026, 9, 26, 13, 0)), 30);
    });

    test('at the start for an event written down inside the lead time', () {
      // "Call mum in 20 minutes" with a lead of 30: exactly when a reminder
      // matters most, and it used to be dropped.
      final start = DateTime.utc(2026, 9, 26, 12, 20);
      expect(at(start, created: now), 0);
      expect(at(start, clock: DateTime.utc(2026, 9, 26, 12, 15), created: now), 0);
      expect(at(start), 0, reason: 'unknown: once too often beats never');
    });

    test('nothing more once the lead reminder of an older event has gone off', () {
      expect(
        at(
          DateTime.utc(2026, 9, 26, 12, 20),
          created: DateTime.utc(2026, 9, 25, 12, 0),
        ),
        isNull,
      );
    });

    test('nothing for an event that already happened', () {
      expect(at(DateTime.utc(2026, 9, 26, 9, 0)), isNull);
      expect(at(now, lead: 0), isNull);
    });

    test('compares instants, not local wall-clock fields', () {
      expect(
        at(DateTime.utc(2026, 9, 26, 14, 0), lead: 0, clock: now.toLocal()),
        0,
      );
    });
  });

  group('inert while uninitialized', () {
    // init() returns early off mobile, so these must not reach a platform
    // channel (which would throw MissingPluginException under flutter test).
    test('scheduleReminder and cancelReminder are no-ops', () async {
      await NotificationService.scheduleReminder(
        eventId: 'e1',
        title: 'Standup',
        whenUtc: DateTime.now().toUtc().add(const Duration(hours: 1)),
        minutesBefore: 30,
      );
      await NotificationService.cancelReminder('e1');
    });

    test('requestPermission reports false rather than throwing', () async {
      expect(await NotificationService.requestPermission(), isFalse);
    });
  });
}
