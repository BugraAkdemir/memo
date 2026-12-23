import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/desktop_alert.dart';
import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/routine.dart';
import '../providers/chat_provider.dart';
import '../providers/routine_notices_provider.dart';
import 'notice_card.dart';

const _alertSource = 'routine';

/// Says on every screen that a routine has a result nobody was sent, or that it
/// gave up. Goes into a [NoticeStack].
class RoutineNoticeCard extends ConsumerStatefulWidget {
  const RoutineNoticeCard({super.key, required this.onOpenRoutines});

  final VoidCallback onOpenRoutines;

  @override
  ConsumerState<RoutineNoticeCard> createState() => _RoutineNoticeCardState();
}

class _RoutineNoticeCardState extends ConsumerState<RoutineNoticeCard> {
  bool _busy = false;
  Set<String> _known = {};

  /// Answered here, but perhaps still in the list of the last poll.
  final Set<String> _answered = {};

  /// The next run of the same routine is news again.
  static String _key(Routine r) =>
      '${r.id}@${r.lastAttemptAt?.toIso8601String()}@${r.notice}';

  static bool _failed(Routine r) => r.notice == 'failed';

  static String _title(Routine r) => L10n.t(
        _failed(r) ? 'routines_notice_failed' : 'routines_notice_ready',
        {'prompt': r.choices.prompt},
      );

  static String _body(Routine r) => _failed(r) ? r.lastError : r.lastContent;

  void _onNews(List<Routine> news) {
    final keys = {for (final r in news) _key(r)};
    _answered.retainAll(keys);
    final alert = ref.read(desktopAlertProvider);
    for (final r in news) {
      if (_known.contains(_key(r)) || _answered.contains(_key(r))) continue;
      final body = _body(r);
      unawaited(alert.raise(
        source: _alertSource,
        key: _key(r),
        title: _title(r),
        body: body.length > 200 ? '${body.substring(0, 199)}…' : body,
      ));
      break; // one at a time; the card says how many more there are
    }
    if (news.isEmpty) unawaited(alert.clear(_alertSource));
    _known = keys;
  }

  Future<void> _seen(Routine r) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      await ref.read(apiClientProvider).routineNoticeSeen(r.id);
      if (!mounted) return;
      _answered.add(_key(r));
      ref.invalidate(routineNoticesProvider);
    } catch (e) {
      if (!mounted) return;
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('routines_update_error', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<List<Routine>>>(routineNoticesProvider, (_, next) {
      final news = next.valueOrNull;
      if (news != null) _onNews(news);
    });
    final open = (ref.watch(routineNoticesProvider).valueOrNull ?? const <Routine>[])
        .where((r) => !_answered.contains(_key(r)))
        .toList();
    if (open.isEmpty) return const SizedBox.shrink();
    final r = open.first;

    return NoticeCard(
      icon: _failed(r) ? Icons.error_outline : Icons.schedule_outlined,
      color: _failed(r) ? MemoTheme.red : MemoTheme.accent,
      title: _title(r),
      lines: [
        if (_body(r).isNotEmpty) _body(r),
        if (open.length > 1) L10n.t('reminder_more', {'n': '${open.length - 1}'}),
      ],
      actions: [
        TextButton(
          onPressed: () {
            widget.onOpenRoutines();
            unawaited(_seen(r));
          },
          child: Text(L10n.t(_failed(r) ? 'routines_open' : 'routines_read')),
        ),
        FilledButton(
          onPressed: _busy ? null : () => unawaited(_seen(r)),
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
