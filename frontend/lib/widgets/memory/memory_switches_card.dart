import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/settings_provider.dart';

/// The two switches of memory: remember at all, and learn facts about the
/// person from conversations without being asked.
class MemorySwitchesCard extends ConsumerWidget {
  const MemorySwitchesCard({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final memory = ref.watch(memoryEnabledProvider);
    final settings = ref.watch(memorySettingsProvider);
    final memoryOn = memory.valueOrNull ?? true;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      child: Column(
        children: [
          _switch(
            c,
            title: L10n.t(memoryOn ? 'memory_active' : 'memory_disabled'),
            desc: L10n.t('memory_toggle_desc'),
            value: memoryOn,
            onChanged: memory.valueOrNull == null
                ? null
                : (_) => ref.read(memoryEnabledProvider.notifier).toggle(),
          ),
          Divider(height: 1, color: c.borderSoft),
          _switch(
            c,
            title: L10n.t('memory_learn_title'),
            desc: L10n.t('memory_learn_desc'),
            value: memoryOn && (settings.valueOrNull?.learnFacts ?? true),
            onChanged: !memoryOn || settings.valueOrNull == null
                ? null
                : (v) =>
                      ref.read(memorySettingsProvider.notifier).setLearnFacts(v),
          ),
        ],
      ),
    );
  }

  Widget _switch(
    ThemeColors c, {
    required String title,
    required String desc,
    required bool value,
    required ValueChanged<bool>? onChanged,
  }) {
    return MergeSemantics(
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 10),
        child: Row(
          children: [
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    title,
                    style: TextStyle(fontSize: 14, color: c.textMain),
                  ),
                  const SizedBox(height: 3),
                  Text(desc, style: TextStyle(fontSize: 12, color: c.textDim)),
                ],
              ),
            ),
            const SizedBox(width: 12),
            Switch(
              value: value,
              activeThumbColor: MemoTheme.accent,
              inactiveThumbColor: c.textDim,
              inactiveTrackColor: c.bgHover,
              trackOutlineColor: WidgetStateProperty.all(c.borderHover),
              onChanged: onChanged,
            ),
          ],
        ),
      ),
    );
  }
}
