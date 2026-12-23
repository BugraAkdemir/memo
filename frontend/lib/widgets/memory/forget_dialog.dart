import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/gpu_info.dart';
import '../../models/memory_lifecycle.dart';
import '../../providers/chat_provider.dart';

/// "/forget [words]": shows what would be deleted before anything is — the
/// saved facts, already ticked, and on request the old chat messages that
/// mention the words too, not ticked. Pops with the ids it deleted.
class ForgetDialog extends ConsumerStatefulWidget {
  final String words;
  final String? chatId;

  const ForgetDialog({super.key, required this.words, this.chatId});

  @override
  ConsumerState<ForgetDialog> createState() => _ForgetDialogState();
}

class _ForgetDialogState extends ConsumerState<ForgetDialog> {
  List<MemorySearchResult> _facts = const [];
  List<MemorySearchResult> _chats = const [];
  int _chatTotal = 0;
  final Set<String> _selected = {};
  bool _loading = true;
  bool _busy = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    final api = ref.read(apiClientProvider);
    try {
      final facts = await api.searchMemoriesToForget(
        widget.words,
        chatId: widget.chatId,
      );
      final chats = await api.searchMemoriesToForget(
        widget.words,
        chatId: widget.chatId,
        chats: true,
        limit: 1,
      );
      if (!mounted) return;
      setState(() {
        _facts = facts.results;
        _selected.addAll(facts.results.map((m) => m.id));
        _chatTotal = chats.total;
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

  Future<void> _showChats() async {
    setState(() => _busy = true);
    try {
      final page = await ref
          .read(apiClientProvider)
          .searchMemoriesToForget(
            widget.words,
            chatId: widget.chatId,
            chats: true,
          );
      if (mounted) setState(() => _chats = page.results);
    } catch (e) {
      if (mounted) setState(() => _error = FriendlyError.describeGeneric(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _delete() async {
    final ids = _selected.toList();
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await ref.read(apiClientProvider).deleteMemoriesByIds(ids);
      if (mounted) Navigator.of(context).pop(ids);
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = FriendlyError.describeGeneric(e);
          _busy = false;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final rows = [..._facts, ..._chats];
    return AlertDialog(
      backgroundColor: theme.bgPanel,
      title: Text(L10n.t('forget_title', {'words': widget.words})),
      content: SizedBox(
        width: 460,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (_loading)
              const Center(child: CircularProgressIndicator())
            else ...[
              if (_error != null)
                Padding(
                  padding: const EdgeInsets.only(bottom: 8),
                  child: Text(
                    '${L10n.t('error')}: $_error',
                    style: TextStyle(color: MemoTheme.red, fontSize: 12),
                  ),
                ),
              if (_error == null || rows.isNotEmpty)
                Text(
                  _facts.isEmpty
                      ? L10n.t('forget_no_facts')
                      : L10n.t('forget_hint'),
                  style: TextStyle(color: theme.textDim, fontSize: 13),
                ),
              if (rows.isNotEmpty) ...[
                const SizedBox(height: 8),
                Flexible(
                  child: ListView.builder(
                    shrinkWrap: true,
                    itemCount: rows.length,
                    itemBuilder: (context, i) => _row(theme, rows[i]),
                  ),
                ),
              ],
              if (_chatTotal > 0 && _chats.isEmpty)
                Align(
                  alignment: Alignment.centerLeft,
                  child: TextButton(
                    onPressed: _busy ? null : _showChats,
                    child: Text(
                      L10n.t('forget_show_chats', {'n': '$_chatTotal'}),
                    ),
                  ),
                ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: _busy ? null : () => Navigator.of(context).pop(),
          child: Text(L10n.t('cancel')),
        ),
        TextButton(
          onPressed: _busy || _selected.isEmpty ? null : _delete,
          style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
          child: Text(
            L10n.t('memory_delete_selected_btn', {'n': '${_selected.length}'}),
          ),
        ),
      ],
    );
  }

  Widget _row(ThemeColors theme, MemorySearchResult m) {
    return CheckboxListTile(
      contentPadding: EdgeInsets.zero,
      controlAffinity: ListTileControlAffinity.leading,
      activeColor: MemoTheme.accent,
      value: _selected.contains(m.id),
      onChanged: _busy
          ? null
          : (on) => setState(() {
              if (on == true) {
                _selected.add(m.id);
              } else {
                _selected.remove(m.id);
              }
            }),
      title: Text(
        m.userMsg.isNotEmpty ? m.userMsg : m.content,
        maxLines: 4,
        overflow: TextOverflow.ellipsis,
        style: TextStyle(fontSize: 13, color: theme.textMain),
      ),
      subtitle: Text(
        memoryDate(m.timestamp),
        style: TextStyle(fontSize: 11, color: theme.textDim),
      ),
    );
  }
}
