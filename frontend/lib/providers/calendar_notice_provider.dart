import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../models/calendar_notice.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// Polls for what messages changed on the calendar and what Memo asks first.
/// Same shape as dueRemindersProvider: always mounted in AppShell, silent while
/// the auth gate is up or the backend is away.
final calendarNoticesProvider =
    StreamProvider.autoDispose<List<CalendarNotice>>((ref) {
  // Watched like in dueRemindersProvider: nothing private stays up at the gate.
  final blocked =
      ref.watch(authGateProvider.select((gate) => authGateBlocked(gate.valueOrNull)));
  if (blocked) return Stream.value(const []);
  var alive = true;
  ref.onDispose(() => alive = false);
  final api = ref.read(apiClientProvider);
  Stream<List<CalendarNotice>> poll() async* {
    while (alive) {
      List<CalendarNotice>? notices;
      try {
        notices = (await api.getCalendarNotices()).map(CalendarNotice.fromJson).toList();
      } catch (e) {
        debugPrint('calendar notices: ${FriendlyError.describeGeneric(e)}');
      }
      if (!alive) return;
      if (notices != null) yield notices;
      if (!alive) return;
      await cancellablePause(ref, const Duration(seconds: 20));
    }
  }

  return poll();
});
