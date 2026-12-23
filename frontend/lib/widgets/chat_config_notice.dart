import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../providers/settings_provider.dart';
import 'settings_dialog.dart';

/// Shown on a new chat, before the first message, while a setting that quietly
/// changes every answer is not at its default: memory off (this chat won't be
/// remembered) or Minimal Mode on (no identity, persona or web search). A tap
/// opens the setting. Renders nothing when both are at their default.
class ChatConfigNotice extends ConsumerWidget {
  const ChatConfigNotice({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final minimalOn = ref.watch(minimalModeProvider).valueOrNull ?? false;
    final memoryOn = ref.watch(memoryEnabledProvider).valueOrNull ?? true;

    final notices = <(String, int)>[
      if (!memoryOn) (L10n.t('chat_notice_memory_off'), SettingsDialog.memoryTabIndex),
      if (minimalOn) (L10n.t('chat_notice_minimal_mode_on'), SettingsDialog.generalTabIndex),
    ];
    if (notices.isEmpty) return const SizedBox.shrink();

    final c = MemoTheme.of(context);
    final radius = BorderRadius.circular(MemoTheme.radiusSm);
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        for (final (text, tab) in notices)
          Padding(
            padding: const EdgeInsets.only(bottom: 8),
            child: Material(
              color: MemoTheme.warningOrange.withValues(alpha: 0.12),
              borderRadius: radius,
              child: InkWell(
                borderRadius: radius,
                onTap: () => showDialog<void>(
                  context: context,
                  builder: (_) => SettingsDialog(initialTab: tab),
                ),
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 9),
                  child: Row(
                    children: [
                      Icon(Icons.info_outline, size: 15, color: MemoTheme.warningOrange),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text(
                          text,
                          style: TextStyle(fontSize: 12, height: 1.35, color: c.textSecondary),
                        ),
                      ),
                      Icon(Icons.chevron_right, size: 16, color: c.textDim),
                    ],
                  ),
                ),
              ),
            ),
          ),
      ],
    );
  }
}
