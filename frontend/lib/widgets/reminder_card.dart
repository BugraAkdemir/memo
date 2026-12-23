import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/desktop_alert.dart';
import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/due_reminder.dart';
import '../providers/chat_provider.dart';
import '../providers/due_reminders_provider.dart';
import 'notice_card.dart';

const _snoozeMinutes = 10;
const _alertSource = 'reminder';

/// The calendar reminder on the desktop and in the browser, on every screen. It
/// stays until it is answered: "10 min later" or "OK". Phones ring by themselves
/// (core/notification_service.dart) and do not mount this. Goes into a
/// [NoticeStack].
class ReminderCard extends ConsumerStatefulWidget {
  const ReminderCard({super.key, required this.onOpenCalendar});

  final VoidCallback onOpenCalendar;

  @override
  ConsumerState<ReminderCard> createState() => _ReminderCardState();
}

class _ReminderCardState extends ConsumerState<ReminderCard> {
  bool _busy = false;

  /// What the last poll listed. A reminder that was not in it is news: a new
  /// one, or one whose ten minutes are over.
  Set<String> _known = {};

  /// Answered here, but perhaps still in the list of the last poll.
  final Set<String> _answered = {};

  void _onDue(List<DueReminder> due) {
    final keys = {for (final r in due) r.key};
    _answered.retainAll(keys);
    final alert = ref.read(desktopAlertProvider);
    for (final r in due) {
      if (_known.contains(r.key) || _answered.contains(r.key)) continue;
      unawaited(alert.raise(source: _alertSource, key: r.key, title: r.title, body: r.when));
      break; // one at a time; the card says how many more there are
    }
    if (due.isEmpty) unawaited(alert.clear(_alertSource));
    _known = keys;
  }

  Future<void> _answer(DueReminder r, {int? snoozeMinutes}) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      await ref
          .read(apiClientProvider)
          .answerReminder(r.id, r.start, snoozeMinutes: snoozeMinutes);
      if (!mounted) return;
      _answered.add(r.key);
      ref.invalidate(dueRemindersProvider);
    } catch (e) {
      if (!mounted) return;
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('reminder_answer_failed', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<List<DueReminder>>>(dueRemindersProvider, (_, next) {
      final due = next.valueOrNull;
      if (due != null) _onDue(due);
    });
    final open = (ref.watch(dueRemindersProvider).valueOrNull ?? const <DueReminder>[])
        .where((r) => !_answered.contains(r.key))
        .toList();
    if (open.isEmpty) return const SizedBox.shrink();
    final r = open.first;

    return NoticeCard(
      icon: Icons.notifications_active_outlined,
      color: MemoTheme.accent,
      title: r.title,
      lines: [
        r.when,
        if (open.length > 1) L10n.t('reminder_more', {'n': '${open.length - 1}'}),
      ],
      actions: [
        TextButton(
          onPressed: widget.onOpenCalendar,
          child: Text(L10n.t('reminder_open_calendar')),
        ),
        TextButton(
          onPressed: _busy ? null : () => unawaited(_answer(r, snoozeMinutes: _snoozeMinutes)),
          child: Text(L10n.t('reminder_snooze', {'n': '$_snoozeMinutes'})),
        ),
        FilledButton(
          onPressed: _busy ? null : () => unawaited(_answer(r)),
          style: FilledButton.styleFrom(
            backgroundColor: MemoTheme.accent,
            foregroundColor: MemoTheme.of(context).textInverse,
          ),
          child: Text(L10n.t('ok')),
        ),
      ],
    );
  }
}
