import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/chat_provider.dart';

/// Settings › Memory › Facts: where Memo keeps the important memory as
/// Markdown notes, a "sync now" button, and linking the notes into an
/// Obsidian vault (docs/MEMORY_NOTES.md).
class MemoryNotesCard extends ConsumerStatefulWidget {
  const MemoryNotesCard({super.key});

  @override
  ConsumerState<MemoryNotesCard> createState() => _MemoryNotesCardState();
}

class _MemoryNotesCardState extends ConsumerState<MemoryNotesCard> {
  List<Map<String, dynamic>> _pools = const [];
  bool _busy = false;
  String? _status;
  final _vault = TextEditingController();

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _vault.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final pools = await ref.read(apiClientProvider).getMemoryNotesPools();
      if (mounted) setState(() => _pools = pools);
    } catch (_) {
      // Older backend without memory notes: the card just stays empty.
    }
  }

  Future<void> _run(Future<String> Function() action) async {
    setState(() {
      _busy = true;
      _status = null;
    });
    try {
      final msg = await action();
      if (mounted) setState(() => _status = msg);
      await _load();
    } catch (e) {
      if (mounted) {
        setState(
          () => _status = L10n.t('mcp_error', {
            'e': FriendlyError.describeGeneric(e),
          }),
        );
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<String> _sync() async {
    final r = await ref.read(apiClientProvider).syncMemoryNotes();
    int n(String k) => (r[k] as num?)?.toInt() ?? 0;
    return L10n.t('memory_notes_synced', {
      'in': '${n('imported') + n('updated') + n('moved') + n('retired')}',
      'out': '${n('exported') + n('removed')}',
    });
  }

  Future<String> _link() async {
    final vault = _vault.text.trim();
    final links = await ref.read(apiClientProvider).linkMemoryNotesVault(vault);
    final ok = links
        .where((l) => l['status'] == 'created' || l['status'] == 'exists')
        .length;
    final failed = links.where(
      (l) => l['status'] != 'created' && l['status'] != 'exists',
    );
    final lines = [
      L10n.t('memory_notes_linked', {'n': '$ok'}),
      for (final l in failed) '${l['pool']}: ${l['status']}',
    ];
    return lines.join('\n');
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: theme.bgPanel,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: theme.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.description_outlined, size: 18, color: theme.textMain),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  L10n.t('memory_notes_title'),
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    color: theme.textMain,
                  ),
                ),
              ),
              TextButton.icon(
                key: const Key('memory_notes_sync'),
                onPressed: _busy ? null : () => _run(_sync),
                icon: const Icon(Icons.sync, size: 16),
                label: Text(L10n.t('memory_notes_sync')),
              ),
            ],
          ),
          const SizedBox(height: 4),
          Text(
            L10n.t('memory_notes_desc'),
            style: TextStyle(fontSize: 12, color: theme.textDim),
          ),
          const SizedBox(height: 10),
          for (final p in _pools)
            Padding(
              padding: const EdgeInsets.only(bottom: 4),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  SizedBox(
                    width: 140,
                    child: Text(
                      '${p['name'] ?? ''}',
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12, color: theme.textMain),
                    ),
                  ),
                  Expanded(
                    child: SelectableText(
                      '${p['dir'] ?? ''}',
                      style: TextStyle(
                        fontSize: 12,
                        fontFamily: MemoTheme.monoFont,
                        color: theme.textDim,
                      ),
                    ),
                  ),
                ],
              ),
            ),
          const SizedBox(height: 10),
          Row(
            children: [
              Expanded(
                child: TextField(
                  key: const Key('memory_notes_vault'),
                  controller: _vault,
                  decoration: InputDecoration(
                    isDense: true,
                    hintText: L10n.t('memory_notes_vault_hint'),
                  ),
                ),
              ),
              const SizedBox(width: 8),
              FilledButton(
                key: const Key('memory_notes_link'),
                onPressed: _busy ? null : () => _run(_link),
                child: Text(L10n.t('memory_notes_vault_link')),
              ),
            ],
          ),
          if (_status != null) ...[
            const SizedBox(height: 8),
            Text(
              _status!,
              style: TextStyle(fontSize: 12, color: theme.textDim),
            ),
          ],
        ],
      ),
    );
  }
}
