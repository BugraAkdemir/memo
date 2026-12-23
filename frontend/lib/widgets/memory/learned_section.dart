import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/gpu_info.dart';
import '../../models/memory_lifecycle.dart';
import '../../providers/chat_provider.dart';

/// Settings › Memory › Recently learned: the facts Memo picked out of chats by
/// itself, each with an undo.
class LearnedSection extends ConsumerStatefulWidget {
  /// Called after an undo, so the lists next door reload.
  final VoidCallback? onChanged;

  const LearnedSection({super.key, this.onChanged});

  @override
  ConsumerState<LearnedSection> createState() => _LearnedSectionState();
}

class _LearnedSectionState extends ConsumerState<LearnedSection> {
  List<MemorySearchResult> _facts = const [];
  bool _loading = true;
  bool _busy = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final facts = await ref
          .read(apiClientProvider)
          .listLearnedFacts(limit: 100);
      if (!mounted) return;
      setState(() {
        _facts = facts;
        _error = null;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = FriendlyError.describeGeneric(e);
        _loading = false;
      });
    }
  }

  Future<void> _undo(MemorySearchResult fact) async {
    final messenger = ScaffoldMessenger.of(context);
    setState(() => _busy = true);
    try {
      final undone = await ref.read(apiClientProvider).undoLearnedFact(fact.id);
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            L10n.t(
              undone ? 'memory_learned_undone' : 'memory_learned_undo_gone',
            ),
          ),
        ),
      );
      if (mounted) {
        await _load();
        widget.onChanged?.call();
      }
    } catch (e) {
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}',
          ),
        ),
      );
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(
          L10n.t('memory_learned_title'),
          style: Theme.of(context).textTheme.titleMedium?.copyWith(
            fontWeight: FontWeight.bold,
            color: c.textMain,
          ),
        ),
        const SizedBox(height: 8),
        Text(
          L10n.t('memory_learned_hint'),
          style: TextStyle(color: c.textDim, fontSize: 13),
        ),
        const SizedBox(height: 12),
        if (_loading)
          const Center(child: CircularProgressIndicator())
        else if (_error != null)
          Text(_error!, style: TextStyle(color: MemoTheme.red, fontSize: 12))
        else if (_facts.isEmpty)
          Text(
            L10n.t('memory_learned_empty'),
            style: TextStyle(color: c.textDim, fontSize: 13),
          )
        else
          for (final f in _facts)
            Container(
              margin: const EdgeInsets.only(bottom: 8),
              padding: const EdgeInsets.fromLTRB(12, 6, 4, 6),
              decoration: BoxDecoration(
                color: c.bgApp,
                borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                border: Border.all(color: c.borderSoft),
              ),
              child: Row(
                children: [
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          f.content,
                          style: TextStyle(fontSize: 13, color: c.textMain),
                        ),
                        const SizedBox(height: 4),
                        Text(
                          memoryDate(f.timestamp),
                          style: TextStyle(fontSize: 11, color: c.textDim),
                        ),
                      ],
                    ),
                  ),
                  TextButton(
                    onPressed: _busy ? null : () => _undo(f),
                    child: Text(L10n.t('memory_learned_undo')),
                  ),
                ],
              ),
            ),
      ],
    );
  }
}
