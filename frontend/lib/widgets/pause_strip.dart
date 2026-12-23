import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../providers/pause_provider.dart';

/// Visible on every screen while Memo is paused, so that a missing briefing or
/// reply is never a riddle. Takes no room otherwise.
class PauseStrip extends ConsumerWidget {
  const PauseStrip({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    ref.watch(pausePollProvider);
    if (!ref.watch(everythingPausedProvider)) return const SizedBox.shrink();
    final c = MemoTheme.of(context);
    return Material(
      color: MemoTheme.warningOrange.withValues(alpha: 0.14),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 4),
        child: Row(
          children: [
            Icon(Icons.pause_circle_outline, size: 16, color: MemoTheme.warningOrange),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                L10n.t('pause_strip'),
                style: TextStyle(fontSize: 12, color: c.textMain),
              ),
            ),
            TextButton(
              onPressed: () => ref.read(everythingPausedProvider.notifier).change(false),
              child: Text(L10n.t('channel_resume')),
            ),
          ],
        ),
      ),
    );
  }
}
