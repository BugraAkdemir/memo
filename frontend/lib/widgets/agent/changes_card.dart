import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/agent.dart';
import '../../providers/chat_provider.dart';
import '../error_retry.dart';

/// The files one reply changed, under that reply: how many lines each gained and
/// lost, a way to read the differences, and a way to take them back.
class ChangesCard extends ConsumerStatefulWidget {
  final String turnId;
  final List<AgentFileChange> files;

  const ChangesCard({super.key, required this.turnId, required this.files});

  @override
  ConsumerState<ChangesCard> createState() => _ChangesCardState();
}

class _ChangesCardState extends ConsumerState<ChangesCard> {
  static const _shown = 5;

  bool _busy = false;

  /// Names of the files taken back from this card.
  final Set<String> _undone = {};

  bool get _allUndone => widget.files.every((f) => _undone.contains(f.name));

  String get _chatId => ref.read(activeChatIdProvider).valueOrNull ?? '';

  Future<void> _undoAll() async {
    final go = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('changes_undo_title')),
        content: SingleChildScrollView(child: Text(L10n.t('changes_undo_ask'))),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(false),
            child: Text(L10n.t('cancel')),
          ),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(true),
            child: Text(L10n.t('agent_undo_confirm')),
          ),
        ],
      ),
    );
    if (go == true && mounted) await _undo();
  }

  /// Takes back all files, or only [name], and says what happened to each.
  Future<void> _undo([String name = '']) async {
    final messenger = ScaffoldMessenger.of(context);
    setState(() => _busy = true);
    try {
      final done = await ref
          .read(apiClientProvider)
          .undoAgentTurn(_chatId, widget.turnId, name: name);
      if (mounted) setState(() => _undone.addAll(done.restored));
      messenger.showSnackBar(SnackBar(
        content: Text([
          if (done.restored.isNotEmpty)
            L10n.t('changes_undone', {'files': done.restored.join(', ')}),
          if (done.kept.isNotEmpty)
            L10n.t('changes_kept', {'files': done.kept.join(', ')}),
        ].join('\n')),
      ));
    } catch (e) {
      messenger.showSnackBar(SnackBar(
        content: Text(
            L10n.t('agent_undo_failed', {'e': FriendlyError.describeGeneric(e)})),
        backgroundColor: MemoTheme.red,
      ));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _open() => showDialog<void>(
        context: context,
        builder: (_) => _ChangesDialog(
          chatId: _chatId,
          turnId: widget.turnId,
          undone: _undone,
          onUndo: _undo,
        ),
      );

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final files = widget.files;
    final more = files.length - _shown;
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.only(top: 8),
      padding: const EdgeInsets.fromLTRB(12, 10, 12, 6),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.difference_outlined, size: 16, color: c.textMuted),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  '${L10n.t('changes_title')} · ${files.length}',
                  style: TextStyle(
                      fontSize: 13, fontWeight: FontWeight.w600, color: c.textMain),
                ),
              ),
            ],
          ),
          const SizedBox(height: 6),
          for (final f in files.take(_shown))
            _FileLine(file: f, undone: _undone.contains(f.name)),
          if (more > 0)
            Padding(
              padding: const EdgeInsets.only(top: 2),
              child: Text(L10n.t('changes_more', {'n': '$more'}),
                  style: TextStyle(fontSize: 12, color: c.textDim)),
            ),
          Wrap(
            spacing: 4,
            children: [
              TextButton(
                onPressed: _open,
                child: Text(L10n.t('changes_open')),
              ),
              if (!_allUndone)
                TextButton(
                  onPressed: _busy ? null : _undoAll,
                  child: Text(L10n.t('changes_undo')),
                ),
            ],
          ),
        ],
      ),
    );
  }
}

/// Name, what happened to it, and +/- lines.
class _FileLine extends StatelessWidget {
  final AgentFileChange file;
  final bool undone;
  const _FileLine({required this.file, required this.undone});

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final tag = undone
        ? L10n.t('changes_state_undone')
        : switch (file.action) {
            'create' => L10n.t('changes_created'),
            'delete' => L10n.t('changes_deleted'),
            _ => '',
          };
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 2),
      child: Row(
        children: [
          Expanded(
            child: Tooltip(
              message: file.name,
              child: Text(
                file.name,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontFamily: MemoTheme.monoFont,
                  fontSize: 12,
                  color: undone ? c.textDim : c.textSecondary,
                  decoration: undone ? TextDecoration.lineThrough : null,
                ),
              ),
            ),
          ),
          if (tag.isNotEmpty) ...[
            const SizedBox(width: 8),
            Text(tag, style: TextStyle(fontSize: 11, color: c.textDim)),
          ],
          if (!file.folder && !file.noText) ...[
            const SizedBox(width: 8),
            Text('+${file.added}',
                style: TextStyle(fontSize: 12, color: MemoTheme.green)),
            const SizedBox(width: 6),
            Text('−${file.removed}',
                style: TextStyle(fontSize: 12, color: MemoTheme.red)),
          ],
        ],
      ),
    );
  }
}

/// The differences, one section per file.
class _ChangesDialog extends ConsumerStatefulWidget {
  final String chatId;
  final String turnId;
  final Set<String> undone;
  final Future<void> Function([String name]) onUndo;

  const _ChangesDialog({
    required this.chatId,
    required this.turnId,
    required this.undone,
    required this.onUndo,
  });

  @override
  ConsumerState<_ChangesDialog> createState() => _ChangesDialogState();
}

class _ChangesDialogState extends ConsumerState<_ChangesDialog> {
  List<AgentFileChange>? _files;
  Object? _error;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() => _error = null);
    try {
      final files = await ref
          .read(apiClientProvider)
          .agentTurnChanges(widget.chatId, widget.turnId);
      if (mounted) setState(() => _files = files);
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _undo(String name) async {
    setState(() => _busy = true);
    await widget.onUndo(name);
    if (mounted) setState(() => _busy = false);
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final files = _files;
    return AlertDialog(
      title: Text(L10n.t('changes_title')),
      content: SizedBox(
        width: 720,
        child: _error != null
            ? ErrorRetryLine(error: _error!, onRetry: _load)
            : files == null
                ? const LinearProgressIndicator()
                : SingleChildScrollView(
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        for (final (i, f) in files.indexed)
                          ExpansionTile(
                            key: ValueKey(f.name),
                            initiallyExpanded: i == 0,
                            tilePadding: EdgeInsets.zero,
                            title: _FileLine(
                              file: f,
                              undone: widget.undone.contains(f.name),
                            ),
                            children: [_body(c, f)],
                          ),
                        const SizedBox(height: 8),
                        Text(L10n.t('changes_commands'),
                            style: TextStyle(fontSize: 11, color: c.textDim)),
                      ],
                    ),
                  ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: Text(L10n.t('close')),
        ),
      ],
    );
  }

  Widget _body(ThemeColors c, AgentFileChange f) {
    final note = TextStyle(fontSize: 12, color: c.textSecondary);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (f.changedSince) Text(L10n.t('changes_later'), style: note),
        if (f.folder)
          Text(L10n.t('changes_folder'), style: note)
        else if (f.noText)
          Text(L10n.t('changes_no_text'), style: note)
        else
          Container(
            color: c.bgElement,
            padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
            child: SelectionArea(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  for (final line in f.diff.split('\n')) _line(c, line),
                ],
              ),
            ),
          ),
        if (!f.changedSince && !widget.undone.contains(f.name))
          Align(
            alignment: AlignmentDirectional.centerStart,
            child: TextButton(
              onPressed: _busy ? null : () => _undo(f.name),
              child: Text(L10n.t('changes_undo_one')),
            ),
          ),
        const SizedBox(height: 8),
      ],
    );
  }

  Widget _line(ThemeColors c, String line) {
    final Color? tint = line.startsWith('+')
        ? MemoTheme.green
        : line.startsWith('-')
            ? MemoTheme.red
            : null;
    return Container(
      color: tint?.withValues(alpha: 0.12),
      child: Text(
        line,
        style: TextStyle(
          fontFamily: MemoTheme.monoFont,
          fontSize: 12,
          height: 1.4,
          color: tint ?? c.textDim,
        ),
      ),
    );
  }
}
