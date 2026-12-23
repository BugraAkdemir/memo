import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/data_notice.dart';
import '../providers/chat_provider.dart';
import '../providers/data_notice_provider.dart';

/// Tells the person that something of theirs could not be read or is not being
/// saved: a damaged settings file, damaged chats, a full disk. Or that connected
/// agents reach the general memory since an update. Stays until it is closed.
/// Above the setup wizard on purpose: that is what a reset settings file brings
/// up, and without a word it looks as if everything was lost.
class DataNoticeCard extends ConsumerWidget {
  const DataNoticeCard({super.key});

  static String? _text(DataNotice n) => switch (n.kind) {
        'config_reset' => L10n.t('notice_config_reset', {'path': n.path}),
        'config_partial' => L10n.t('notice_config_partial', {'path': n.path}),
        'chats_damaged' =>
          L10n.t('notice_chats_damaged', {'n': '${n.count}', 'path': n.path}),
        'chats_not_saved' => L10n.t('notice_chats_not_saved'),
        'mcp_general_memory' =>
          L10n.t('notice_mcp_general_memory', {'names': n.names.join(', ')}),
        _ => null,
      };

  Future<void> _close(WidgetRef ref, DataNotice notice) async {
    ref.read(closedNoticesProvider.notifier).state = {
      ...ref.read(closedNoticesProvider),
      notice.id,
    };
    final api = ref.read(apiClientProvider);
    try {
      await api.dismissNotice(notice.id);
    } catch (e) {
      // Closed here all the same; it may come back after a restart.
      debugPrint('notices: dismiss failed: $e');
    }
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    // An answer was just saved, or was not.
    ref.listen(isSendingProvider, (before, now) {
      if (before == true && !now) ref.invalidate(dataNoticesProvider);
    });
    final closed = ref.watch(closedNoticesProvider);
    final notices = (ref.watch(dataNoticesProvider).valueOrNull ?? const <DataNotice>[])
        .where((n) => !closed.contains(n.id) && _text(n) != null);
    if (notices.isEmpty) return const SizedBox.shrink();
    final notice = notices.first;
    final c = MemoTheme.of(context);
    return Positioned(
      top: 0,
      left: 0,
      right: 0,
      child: SafeArea(
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: Center(
            heightFactor: 1,
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 560),
              child: Material(
                color: c.bgPanel,
                elevation: 6,
                shape: RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
                  side: BorderSide(color: MemoTheme.warningOrange),
                ),
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(14, 12, 14, 8),
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Icon(Icons.warning_amber_rounded,
                              size: 20, color: MemoTheme.warningOrange),
                          const SizedBox(width: 10),
                          Expanded(
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Text(
                                  _text(notice)!,
                                  style: TextStyle(fontSize: 13, color: c.textMain, height: 1.4),
                                ),
                                if (notice.detail.isNotEmpty)
                                  Padding(
                                    padding: const EdgeInsets.only(top: 4),
                                    child: Text(
                                      notice.detail,
                                      maxLines: 3,
                                      overflow: TextOverflow.ellipsis,
                                      style: TextStyle(fontSize: 11, color: c.textDim),
                                    ),
                                  ),
                              ],
                            ),
                          ),
                        ],
                      ),
                      Align(
                        alignment: Alignment.centerRight,
                        child: TextButton(
                          onPressed: () => unawaited(_close(ref, notice)),
                          child: Text(L10n.t('notice_close')),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
