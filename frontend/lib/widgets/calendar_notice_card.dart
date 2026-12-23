import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/calendar_reminder_bridge.dart';
import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/calendar_notice.dart';
import '../providers/calendar_notice_provider.dart';
import '../providers/chat_provider.dart';

/// Says what a message changed on the calendar, with Undo, and asks before a
/// message somebody else wrote changes anything. One notice at a time, on every
/// screen; it stays until it is answered.
class CalendarNoticeCard extends ConsumerStatefulWidget {
  const CalendarNoticeCard({super.key});

  @override
  ConsumerState<CalendarNoticeCard> createState() => _CalendarNoticeCardState();
}

class _CalendarNoticeCardState extends ConsumerState<CalendarNoticeCard> {
  bool _busy = false;

  /// Answered here, but perhaps still in the list of the last poll.
  final Set<String> _answered = {};

  static String? _title(CalendarNotice n) => switch (n.kind) {
        'added' => L10n.t('calendar_notice_added'),
        'removed' => L10n.t('calendar_notice_removed'),
        'suggest_add' => L10n.t('calendar_notice_suggest_add', {'who': n.who}),
        'suggest_remove' when n.who.isNotEmpty =>
          L10n.t('calendar_notice_suggest_remove', {'who': n.who}),
        'suggest_remove' when n.events.length > 1 => L10n.t('calendar_notice_which'),
        'suggest_remove' => L10n.t('calendar_notice_confirm_remove'),
        _ => null,
      };

  Future<void> _answer(CalendarNotice n, String action, {String eventId = ''}) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      await ref.read(apiClientProvider).answerCalendarNotice(n.id, action, eventId: eventId);
      if (!mounted) return;
      _answered.add(n.id);
      ref.invalidate(calendarNoticesProvider);
      ref.read(calendarRevisionProvider.notifier).state++;
      CalendarReminderBridge.requestSync();
    } catch (e) {
      if (!mounted) return;
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('calendar_notice_failed', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Widget _action(String key, CalendarNotice n, String action, {bool main = false}) {
    final onPressed = _busy ? null : () => unawaited(_answer(n, action));
    final label = Text(L10n.t(key));
    return main
        ? FilledButton(
            onPressed: onPressed,
            style: FilledButton.styleFrom(
              backgroundColor: MemoTheme.accent,
              foregroundColor: Colors.white,
            ),
            child: label,
          )
        : TextButton(onPressed: onPressed, child: label);
  }

  @override
  Widget build(BuildContext context) {
    final notices = (ref.watch(calendarNoticesProvider).valueOrNull ?? const <CalendarNotice>[])
        .where((n) => !_answered.contains(n.id) && n.events.isNotEmpty && _title(n) != null);
    if (notices.isEmpty) return const SizedBox.shrink();
    final n = notices.first;
    final c = MemoTheme.of(context);
    final choose = n.kind == 'suggest_remove' && n.events.length > 1;

    return Positioned(
      top: 64,
      left: 12,
      right: 12,
      child: SafeArea(
        child: Align(
          alignment: Alignment.topCenter,
          heightFactor: 1,
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 480),
            child: Material(
              color: Colors.transparent,
              child: Container(
                padding: const EdgeInsets.fromLTRB(14, 12, 14, 8),
                decoration: BoxDecoration(
                  color: c.bgElement,
                  borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
                  border: Border.all(color: c.borderSoft),
                  boxShadow: MemoTheme.shadowLg,
                ),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Icon(Icons.event_outlined, size: 18, color: MemoTheme.accent),
                        const SizedBox(width: 10),
                        Expanded(
                          child: Text(
                            _title(n)!,
                            style: TextStyle(
                              fontSize: 13.5,
                              height: 1.35,
                              fontWeight: FontWeight.w600,
                              color: c.textMain,
                            ),
                          ),
                        ),
                      ],
                    ),
                    const SizedBox(height: 6),
                    for (final e in n.events)
                      if (choose)
                        TextButton.icon(
                          onPressed: _busy ? null : () => unawaited(_answer(n, 'accept', eventId: e.id)),
                          icon: Icon(Icons.event_busy_outlined, size: 18, color: MemoTheme.red),
                          label: Text(e.label, style: TextStyle(fontSize: 13, color: c.textMain)),
                        )
                      else
                        Padding(
                          padding: const EdgeInsets.only(left: 28),
                          child: Text(e.label, style: TextStyle(fontSize: 13, color: c.textMain)),
                        ),
                    if (n.conflict)
                      Padding(
                        padding: const EdgeInsets.only(left: 28, top: 4),
                        child: Text(
                          L10n.t('calendar_notice_conflict'),
                          style: TextStyle(fontSize: 12, color: MemoTheme.warningOrange),
                        ),
                      ),
                    const SizedBox(height: 4),
                    Align(
                      alignment: Alignment.centerRight,
                      child: Wrap(
                        spacing: 4,
                        runSpacing: 4,
                        children: [
                          if (n.kind == 'added' || n.kind == 'removed') ...[
                            _action('calendar_notice_undo', n, 'undo'),
                            _action('ok', n, 'dismiss'),
                          ] else if (n.kind == 'suggest_add') ...[
                            _action('calendar_notice_no', n, 'dismiss'),
                            _action('calendar_add', n, 'accept', main: true),
                          ] else if (choose)
                            _action('calendar_notice_none', n, 'dismiss')
                          else ...[
                            _action('calendar_notice_keep', n, 'dismiss'),
                            _action('calendar_notice_remove', n, 'accept', main: true),
                          ],
                        ],
                      ),
                    ),
                  ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
