import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/notification_service.dart';
import '../core/theme.dart';
import '../models/twin_reminders.dart';
import '../providers/calendar_notice_provider.dart';
import '../providers/chat_provider.dart';
import '../providers/twin_reminders_provider.dart';
import 'briefing_panel.dart';

/// Shows a new briefing, a meeting note or a promise whose date has come, one at
/// a time and on every screen, until it is answered.
class TwinReminderCard extends ConsumerStatefulWidget {
  const TwinReminderCard({super.key});

  @override
  ConsumerState<TwinReminderCard> createState() => _TwinReminderCardState();
}

class _TwinReminderCardState extends ConsumerState<TwinReminderCard> {
  bool _busy = false;

  /// Answered here, but perhaps still in the answer of the last poll.
  final Set<String> _answered = {};

  /// Already announced by the phone itself.
  final Set<String> _notified = {};

  static String _briefingKey(Map<String, dynamic> b) => 'briefing:${b['key']}';
  static String _promiseKey(Map<String, dynamic> p) => 'promise:${p['id']}';

  static String _promiseText(Map<String, dynamic> p) =>
      L10n.t('twin_promise_due', {'what': '${p['summary'] ?? ''}', 'who': '${p['address'] ?? ''}'});

  /// What to show now: the title and its key, briefings first.
  (String, String)? _current(TwinReminders? r) {
    final b = r?.briefing;
    if (b != null && !_answered.contains(_briefingKey(b))) {
      return (_briefingKey(b), briefingCardTitle(b));
    }
    for (final p in r?.promises ?? const <Map<String, dynamic>>[]) {
      if (!_answered.contains(_promiseKey(p))) return (_promiseKey(p), _promiseText(p));
    }
    return null;
  }

  Future<void> _answer(String key, String operation, Map<String, dynamic> args) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      await ref.read(apiClientProvider).callTwin(operation, args);
      if (!mounted) return;
      _answered.add(key);
      ref.invalidate(twinRemindersProvider);
    } catch (e) {
      if (!mounted) return;
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('twin_reminder_failed', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _open(Map<String, dynamic> b) async {
    unawaited(_answer(_briefingKey(b), 'briefing_read', {'key': b['key']}));
    await showDialog<void>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(briefingCardTitle(b)),
        content: SizedBox(
          width: 480,
          child: SingleChildScrollView(child: BriefingCardBody(briefing: b)),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx), child: Text(L10n.t('close'))),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    ref.listen(twinRemindersProvider, (_, next) {
      final now = _current(next.valueOrNull);
      if (now == null || !_notified.add(now.$1)) return;
      unawaited(NotificationService.showNow(id: now.$1, title: now.$2));
    });
    final r = ref.watch(twinRemindersProvider).valueOrNull;
    final now = _current(r);
    // A question about the calendar uses the same place and comes first.
    final calendarAsks = ref.watch(calendarNoticesProvider).valueOrNull?.isNotEmpty ?? false;
    if (r == null || now == null || calendarAsks) return const SizedBox.shrink();
    final (key, text) = now;
    final briefing = r.briefing != null && key == _briefingKey(r.briefing!) ? r.briefing : null;
    final c = MemoTheme.of(context);
    final id = key.substring(key.indexOf(':') + 1);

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
                        Icon(
                          briefing != null ? Icons.wb_twilight_outlined : Icons.handshake_outlined,
                          size: 18,
                          color: MemoTheme.accent,
                        ),
                        const SizedBox(width: 10),
                        Expanded(
                          child: Text(
                            text,
                            style: TextStyle(fontSize: 13.5, height: 1.4, color: c.textMain),
                          ),
                        ),
                      ],
                    ),
                    Align(
                      alignment: Alignment.centerRight,
                      child: Wrap(
                        spacing: 4,
                        children: [
                          TextButton(
                            onPressed: _busy
                                ? null
                                : () => briefing != null
                                    ? _answer(key, 'briefing_read', {'key': id})
                                    : _answer(key, 'reminder_seen', {'id': id}),
                            child: Text(L10n.t('close')),
                          ),
                          FilledButton(
                            onPressed: _busy
                                ? null
                                : () => briefing != null
                                    ? _open(briefing)
                                    : _answer(key, 'resolve_commitment', {'id': id}),
                            child: Text(
                              L10n.t(briefing != null ? 'twin_reminder_open' : 'twin_promise_done'),
                            ),
                          ),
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
