import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/memory_lifecycle.dart';
import '../../providers/chat_provider.dart';

/// "Delete this chat?" and, when Memo kept something of it, whether to forget
/// that too. Pops with null (cancelled) or with that answer.
class DeleteChatDialog extends ConsumerStatefulWidget {
  final String chatId;
  final String title;

  /// What Memo keeps of the chat, when the caller has asked already.
  final ChatMemories? kept;

  const DeleteChatDialog({
    super.key,
    required this.chatId,
    required this.title,
    this.kept,
  });

  @override
  ConsumerState<DeleteChatDialog> createState() => _DeleteChatDialogState();
}

class _DeleteChatDialogState extends ConsumerState<DeleteChatDialog> {
  late ChatMemories _kept = widget.kept ?? const ChatMemories();
  bool _forget = false;

  @override
  void initState() {
    super.initState();
    if (widget.kept == null) _load();
  }

  /// The question is an extra: when it cannot be asked (memory not reachable,
  /// no permission) the chat can still be deleted.
  Future<void> _load() async {
    try {
      final kept = await ref
          .read(apiClientProvider)
          .memoriesFromChat(widget.chatId);
      if (mounted) setState(() => _kept = kept);
    } catch (_) {}
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return AlertDialog(
      backgroundColor: c.bgPanel,
      title: Text(L10n.t('delete_chat_title')),
      content: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(L10n.t('delete_chat_confirm_name', {'title': widget.title})),
            if (!_kept.isEmpty) ...[
              const SizedBox(height: 12),
              CheckboxListTile(
                contentPadding: EdgeInsets.zero,
                controlAffinity: ListTileControlAffinity.leading,
                activeColor: MemoTheme.accent,
                value: _forget,
                onChanged: (v) => setState(() => _forget = v ?? false),
                title: Text(L10n.t('delete_chat_forget')),
                subtitle: Text(
                  L10n.t('delete_chat_forget_desc', {
                    'facts': '${_kept.facts}',
                    'messages': '${_kept.messages}',
                  }),
                  style: TextStyle(fontSize: 12, color: c.textDim),
                ),
              ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: Text(L10n.t('cancel')),
        ),
        TextButton(
          onPressed: () => Navigator.pop(context, _forget),
          style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
          child: Text(L10n.t('delete')),
        ),
      ],
    );
  }
}
