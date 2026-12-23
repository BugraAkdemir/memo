// SPDX-License-Identifier: AGPL-3.0-or-later

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/agent.dart';
import '../../providers/chat_provider.dart';

/// Takes back the last file change the agent made in [chatId]: says which file
/// and what happens to it, asks, and names the file again when done. A file that
/// was changed since is never overwritten; the person can keep both.
Future<void> undoAgentEditWithQuestion(
  BuildContext context,
  WidgetRef ref,
  String chatId,
) async {
  final api = ref.read(apiClientProvider);
  final messenger = ScaffoldMessenger.of(context);
  void say(String text, {bool error = false}) {
    messenger.showSnackBar(SnackBar(
      content: Text(text),
      backgroundColor: error ? MemoTheme.red : null,
    ));
  }

  try {
    final info = chatId.isEmpty ? null : await api.peekAgentUndo(chatId);
    if (info == null) {
      say(L10n.t('agent_undo_nothing'));
      return;
    }
    if (!context.mounted) return;
    final go = await showDialog<bool>(
      context: context,
      builder: (_) => _UndoQuestion(info: info),
    );
    if (go != true) return;
    final done =
        await api.undoAgentEdit(chatId, info.id, keepBoth: info.changedSince);
    say(_doneText(done));
  } catch (e) {
    say(
      L10n.t('agent_undo_failed', {'e': FriendlyError.describeGeneric(e)}),
      error: true,
    );
  }
}

String _doneText(AgentUndoInfo done) {
  if (done.keptAs.isNotEmpty) {
    return L10n.t('agent_undone_kept', {
      'file': done.name,
      'old': done.keptAs.split(RegExp(r'[/\\]')).last,
    });
  }
  if (done.changedSince) return L10n.t('agent_undone_left', {'file': done.name});
  return switch (done.action) {
    'create' => L10n.t('agent_undone_create', {'file': done.name}),
    'delete' => L10n.t('agent_undone_delete', {'file': done.name}),
    _ => L10n.t('agent_undone', {'file': done.name}),
  };
}

class _UndoQuestion extends StatelessWidget {
  final AgentUndoInfo info;
  const _UndoQuestion({required this.info});

  @override
  Widget build(BuildContext context) {
    final String text;
    final String button;
    if (info.changedSince) {
      final created = info.action == 'create';
      text = L10n.t(created ? 'agent_undo_changed_create' : 'agent_undo_changed');
      button = L10n.t(created ? 'agent_undo_leave' : 'agent_undo_keep_both');
    } else {
      text = L10n.t(switch (info.action) {
        'create' => 'agent_undo_ask_create',
        'delete' => 'agent_undo_ask_delete',
        _ => 'agent_undo_ask_modify',
      });
      button = L10n.t('agent_undo_confirm');
    }
    return AlertDialog(
      title: Text(L10n.t('agent_undo')),
      content: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            SelectableText(
              info.name,
              style: TextStyle(
                fontFamily: MemoTheme.monoFont,
                fontSize: 13,
                color: MemoTheme.of(context).textMain,
              ),
            ),
            const SizedBox(height: 10),
            Text(text),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(false),
          child: Text(L10n.t('cancel')),
        ),
        FilledButton(
          onPressed: () => Navigator.of(context).pop(true),
          child: Text(button),
        ),
      ],
    );
  }
}
