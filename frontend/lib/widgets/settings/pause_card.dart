import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/pause_provider.dart';

/// The one switch that stops everything Memo does without being asked.
class PauseCard extends ConsumerWidget {
  const PauseCard({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final paused = ref.watch(everythingPausedProvider);
    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: paused ? MemoTheme.warningOrange : c.borderSoft),
      ),
      child: Row(
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  L10n.t('pause_title'),
                  style: TextStyle(fontSize: 14, fontWeight: FontWeight.w600, color: c.textMain),
                ),
                const SizedBox(height: 4),
                Text(
                  L10n.t('pause_desc'),
                  style: TextStyle(fontSize: 12, height: 1.45, color: c.textDim),
                ),
              ],
            ),
          ),
          const SizedBox(width: 12),
          Semantics(
            label: L10n.t('pause_title'),
            child: Switch(
              value: paused,
              onChanged: (v) => ref.read(everythingPausedProvider.notifier).change(v),
              activeThumbColor: MemoTheme.accent,
              inactiveThumbColor: c.textDim,
              inactiveTrackColor: c.bgHover,
              trackOutlineColor: WidgetStateProperty.all(c.borderHover),
            ),
          ),
        ],
      ),
    );
  }
}
