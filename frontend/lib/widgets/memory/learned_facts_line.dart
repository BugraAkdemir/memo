import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/chat_provider.dart';
import '../../providers/learned_facts_provider.dart';

/// "Memo learned: …" with an undo, above the message box, when Memo picked up
/// a fact from the open chat by itself. Nothing otherwise.
class LearnedFactsLine extends ConsumerWidget {
  const LearnedFactsLine({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final chatId = ref.watch(activeChatIdProvider).valueOrNull ?? '';
    final facts = ref
        .watch(learnedFactsProvider)
        .where((f) => f.sessionId.isNotEmpty && f.sessionId == chatId)
        .toList();
    if (facts.isEmpty) return const SizedBox.shrink();
    final c = MemoTheme.of(context);
    return Container(
      key: const Key('learnedFactsLine'),
      margin: const EdgeInsets.fromLTRB(16, 4, 16, 4),
      padding: const EdgeInsets.fromLTRB(12, 4, 4, 4),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: c.borderSoft),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.only(top: 9),
            child: Icon(
              Icons.lightbulb_outline,
              size: 15,
              color: MemoTheme.accent,
            ),
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Column(
              children: [
                // The latest few; all of them are under Settings › Memory.
                for (final f in facts.reversed.take(3))
                  Row(
                    children: [
                      Expanded(
                        child: Text(
                          L10n.t('memory_learned_line', {'text': f.content}),
                          maxLines: 3,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 12, color: c.textMuted),
                        ),
                      ),
                      TextButton(
                        onPressed: () => _undo(context, ref, f.id),
                        child: Text(L10n.t('memory_learned_undo')),
                      ),
                    ],
                  ),
              ],
            ),
          ),
          IconButton(
            icon: const Icon(Icons.close, size: 16),
            color: c.textDim,
            tooltip: L10n.t('close'),
            onPressed: () => ref
                .read(learnedFactsProvider.notifier)
                .dismiss(facts.map((f) => f.id)),
          ),
        ],
      ),
    );
  }

  Future<void> _undo(BuildContext context, WidgetRef ref, String id) async {
    final messenger = ScaffoldMessenger.of(context);
    String message;
    try {
      final undone = await ref.read(learnedFactsProvider.notifier).undo(id);
      message = L10n.t(
        undone ? 'memory_learned_undone' : 'memory_learned_undo_gone',
      );
    } catch (e) {
      message = '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}';
    }
    messenger.showSnackBar(SnackBar(content: Text(message)));
  }
}
