import 'package:flutter/services.dart' show PlatformException;
import 'package:flutter/widgets.dart'
    show AppLifecycleState, VoidCallback, WidgetsBinding, debugPrint;
import 'package:flutter_local_notifications/flutter_local_notifications.dart';
import 'package:timezone/data/latest.dart' as tzdata;
import 'package:timezone/timezone.dart' as tz;

import 'l10n.dart';
import 'platform_capabilities.dart';

/// OS-level calendar reminders on Android and iOS.
///
/// Reminders are *scheduled with the OS* rather than delivered over a live
/// connection, so they fire even when the app is closed and the phone has
/// never heard from the backend since — which is the whole point of a phone
/// client for a self-hosted assistant.
///
/// Ported from the retired mobile/ client, minus its routine notifications:
/// those polled `GET /api/routines/mobile-ready`, an endpoint the backend
/// removed in v3.9.0, so that half had already been dead code for months.
///
/// Scheduling is inert on desktop and web. [init] itself checks
/// [notificationsSupported] and returns without doing anything, and every
/// other method early-returns while uninitialized — so no call site needs a
/// platform check of its own. On Linux and macOS [showOnDesktop] shows one right
/// away while the app runs; it reports whether that worked, because it depends
/// on the session (Linux) or on permission and signing (macOS).
class NotificationService {
  NotificationService._();

  static final _plugin = FlutterLocalNotificationsPlugin();
  static bool _initialized = false;
  static bool get initialized => _initialized;
  static const _calendarPayloadPrefix = 'memo-calendar:';

  /// Visible for tests only — lets a suite reset the one-shot [init] guard.
  static void resetForTest() => _initialized = false;

  /// Reminder IDs live in a reserved band so they can be cancelled and
  /// rescheduled without touching any other notification this app shows.
  static const int _reminderBase = 100000;

  /// The band of [showNow], next to the one above.
  static const int _noticeBase = 200000;

  static Future<void> init() async {
    if (_initialized || !notificationsSupported) return;

    tzdata.initializeTimeZones();

    const android = AndroidInitializationSettings('@mipmap/ic_launcher');
    const darwin = DarwinInitializationSettings(
      // Deliberately false, unlike the mobile client this is ported from:
      // it requested permission inside init(), which fired a system prompt
      // on first launch before the user had seen any of Memo's own UI.
      // [requestPermission] below is called from the setup wizard instead,
      // where there is room to say why it is being asked for.
      requestAlertPermission: false,
      requestBadgePermission: false,
      requestSoundPermission: false,
    );
    const settings =
        InitializationSettings(android: android, iOS: darwin, macOS: darwin);

    await _plugin.initialize(settings);
    _initialized = true;
  }

  /// Asks for notification permission, at a moment chosen by the caller.
  ///
  /// Returns false when permission was refused or is unavailable. Safe to
  /// call more than once: both platforms return the already-granted answer
  /// rather than prompting again.
  static Future<bool> requestPermission() async {
    if (!_initialized) return false;
    final android = _plugin.resolvePlatformSpecificImplementation<
        AndroidFlutterLocalNotificationsPlugin>();
    if (android != null) {
      return await android.requestNotificationsPermission() ?? false;
    }
    final darwin = _plugin.resolvePlatformSpecificImplementation<
        IOSFlutterLocalNotificationsPlugin>();
    if (darwin != null) {
      return await darwin.requestPermissions(
            alert: true,
            badge: true,
            sound: true,
          ) ??
          false;
    }
    return false;
  }

  // Channel title/description are localized at use time, so this cannot be
  // const.
  static NotificationDetails get _reminderDetails => NotificationDetails(
        android: AndroidNotificationDetails(
          'calendar_reminders',
          L10n.t('notif_channel_reminders'),
          channelDescription: L10n.t('notif_channel_reminders_desc'),
          importance: Importance.high,
          priority: Priority.high,
        ),
      );

  /// Stable per-event notification id inside the reserved band.
  ///
  /// Exposed for tests: the banding is the reason a reminder can be
  /// cancelled later without having stored anything, so it is worth
  /// asserting rather than trusting.
  static int reminderId(String eventId) =>
      _reminderBase + (eventId.hashCode & 0x7FFF);

  /// How many minutes before an event starting at [startUtc] the phone should
  /// ring, given the [leadMinutes] setting and [nowUtc]; null for not at all.
  ///
  /// "Call mum in 20 minutes" with a lead of 30 rings at the start itself: the
  /// lead time was over before the event was written down ([createdUtc]). Once
  /// the lead reminder of an older event has gone off there is no second one.
  ///
  /// Pure, and separate from [scheduleReminder], so the decision is testable
  /// without a platform channel — the plugin itself cannot be exercised off
  /// a device.
  static int? minutesBeforeFor({
    required DateTime startUtc,
    required int leadMinutes,
    required DateTime nowUtc,
    DateTime? createdUtc,
  }) {
    if (!startUtc.isAfter(nowUtc)) return null;
    final at = fireTimeUtc(startUtc: startUtc, leadMinutes: leadMinutes);
    if (at.isAfter(nowUtc)) return leadMinutes;
    return createdUtc == null || createdUtc.isAfter(at) ? 0 : null;
  }

  /// The instant a reminder should fire: [leadMinutes] before [startUtc].
  static DateTime fireTimeUtc({
    required DateTime startUtc,
    required int leadMinutes,
  }) =>
      startUtc.toUtc().subtract(Duration(minutes: leadMinutes));

  /// Schedules a reminder for [eventId] at [whenUtc] (an absolute instant).
  ///
  /// Scheduled in UTC so the OS fires at the right moment regardless of how
  /// the device's timezone is configured. A past [whenUtc] is a no-op rather
  /// than an error — a calendar load will routinely contain events whose
  /// reminder window has already gone by.
  static Future<void> scheduleReminder({
    required String eventId,
    required String title,
    required DateTime whenUtc,
    required int minutesBefore,
    bool allDay = false,
  }) async {
    if (!_initialized) return;
    final fireAt = tz.TZDateTime.from(whenUtc.toUtc(), tz.UTC);
    if (fireAt.isBefore(tz.TZDateTime.now(tz.UTC))) return;

    final body = allDay
        ? L10n.t('reminder_today')
        : minutesBefore > 0
            ? L10n.t('notif_starts_in_min', {'n': '$minutesBefore'})
            : L10n.t('notif_starts_now');

    await _plugin.zonedSchedule(
      reminderId(eventId),
      title,
      body,
      fireAt,
      _reminderDetails,
      androidScheduleMode: AndroidScheduleMode.exactAllowWhileIdle,
      uiLocalNotificationDateInterpretation:
          UILocalNotificationDateInterpretation.absoluteTime,
      payload: '$_calendarPayloadPrefix$eventId',
    );
  }

  /// Shows a notification at once, for something that came up while the app is
  /// running. [id] keeps the same thing from appearing twice.
  static Future<void> showNow({required String id, required String title}) async {
    if (!_initialized) return;
    await _plugin.show(
      _noticeBase + (id.hashCode & 0x7FFF),
      title,
      null,
      _reminderDetails,
    );
  }

  /// Recover ownership after restart; never cancel unrelated notifications.
  static Future<Set<String>> pendingReminders() async {
    if (!_initialized) return {};
    final ids=<String>{};
    for (final request in await _plugin.pendingNotificationRequests()) {
      final payload=request.payload;
      if (payload!=null && payload.startsWith(_calendarPayloadPrefix)) {
        ids.add(payload.substring(_calendarPayloadPrefix.length));
      } else if (payload==null && request.id>=_reminderBase && request.id<_reminderBase+0x8000) {
        // Prior versions omitted payloads. Replace their reserved-band alarms
        // once with the complete current snapshot and owned payloads.
        await _plugin.cancel(request.id);
      }
    }
    return ids;
  }

  /// Below [_reminderBase], so reminders never touch it.
  static const int _permissionId = 99001;

  /// Says that the agent waits for an answer, when Memo is not on screen. A
  /// no-op on desktop (the window comes forward instead) and on the web.
  static Future<void> showPermissionWaiting(String toolName) async {
    if (!_initialized) return;
    final state = WidgetsBinding.instance.lifecycleState;
    if (state == null || state == AppLifecycleState.resumed) return;
    try {
      await _plugin.show(
        _permissionId,
        L10n.t('notif_agent_waiting_title'),
        L10n.t('notif_agent_waiting_body', {'tool': toolName}),
        NotificationDetails(
          android: AndroidNotificationDetails(
            'agent_permission',
            L10n.t('notif_agent_waiting_title'),
            importance: Importance.high,
            priority: Priority.high,
          ),
        ),
      );
    } on PlatformException catch (e) {
      debugPrint('notification: agent question not shown: $e');
    }
  }

  static Future<void> cancelPermissionWaiting() async {
    if (!_initialized) return;
    await _plugin.cancel(_permissionId);
  }

  static const int _desktopBase = 300000;
  static bool _desktopReady = false;
  static VoidCallback? _onDesktopTap;

  /// Shows a notification at once in the desktop's own notification centre.
  /// [key] identifies what it is about: the same key replaces its notification.
  /// Returns false when this desktop cannot show one; the caller then has to
  /// reach the person another way.
  static Future<bool> showOnDesktop({
    required String key,
    required String title,
    required String body,
    VoidCallback? onTap,
  }) async {
    if (!desktopNotificationsSupported) return false;
    _onDesktopTap = onTap;
    try {
      final mac = _plugin.resolvePlatformSpecificImplementation<
          MacOSFlutterLocalNotificationsPlugin>();
      if (mac == null &&
          _plugin.resolvePlatformSpecificImplementation<
                  LinuxFlutterLocalNotificationsPlugin>() ==
              null) {
        return false;
      }
      if (!_desktopReady) {
        await _plugin.initialize(
          InitializationSettings(
            macOS: const DarwinInitializationSettings(
              requestAlertPermission: false,
              requestBadgePermission: false,
              requestSoundPermission: false,
            ),
            linux: LinuxInitializationSettings(
              defaultActionName: L10n.t('tray_open'),
            ),
          ),
          onDidReceiveNotificationResponse: (_) => _onDesktopTap?.call(),
        );
        _desktopReady = true;
      }
      // Asked for when there is something to say, not at the first start.
      if (mac != null &&
          !(await mac.requestPermissions(alert: true, sound: true) ?? false)) {
        return false;
      }
      await _plugin.show(
        _desktopBase + (key.hashCode & 0x7FFF),
        title,
        body,
        const NotificationDetails(
          linux: LinuxNotificationDetails(),
          macOS: DarwinNotificationDetails(),
        ),
      );
      return true;
    } catch (e) {
      debugPrint('notifications: desktop notification failed: $e');
      return false;
    }
  }

  /// Cancels a previously scheduled reminder. A no-op when nothing was
  /// scheduled for [eventId].
  static Future<void> cancelReminder(String eventId) async {
    if (!_initialized) return;
    await _plugin.cancel(reminderId(eventId));
  }
}
