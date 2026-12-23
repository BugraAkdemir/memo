import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/answer_memory.dart';
import '../../providers/chat_provider.dart';
import '../settings_dialog.dart';

/// The memories that went into one answer, each with a way to correct or to
/// forget it. [index] is the place of the answer in the server's chat.
Future<void> showAnswerMemories(
  BuildContext context, {
  required String chatId,
  required int index,
}) =>
    showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      // Opaque: in the frosted light theme the panel colour is translucent.
      backgroundColor: MemoTheme.of(context).bgPanel.withValues(alpha: 1),
      constraints: const BoxConstraints(maxWidth: 560),
      builder: (_) => AnswerMemoriesSheet(chatId: chatId, index: index),
    );

/// A memory this long is no fact any more but a text, and every fact rides along
/// with the messages it fits to.
const _maxMemoryLength = 600;

/// "Remember this" in the menu of a message: saves its text and says so.
Future<void> rememberMessage(BuildContext context, WidgetRef ref, String text) async {
  final messenger = ScaffoldMessenger.of(context);
  final content = text.trim();
  if (content.isEmpty) return;
  String result;
  if (content.characters.length > _maxMemoryLength) {
    result = L10n.t('remember_this_too_long');
  } else {
    try {
      final reason = await ref.read(apiClientProvider).rememberText(
            content,
            chatId: ref.read(activeChatIdProvider).valueOrNull ?? '',
          );
      result = _rememberResult(reason);
    } catch (e) {
      result = L10n.t('memory_cmd_save_failed', {'e': FriendlyError.describeGeneric(e)});
    }
  }
  messenger.showSnackBar(SnackBar(content: Text(result)));
}

String _rememberResult(String reason) => switch (reason) {
      '' => L10n.t('remember_this_done'),
      'no_project' => L10n.t('remember_this_no_project'),
      _ => L10n.t('remember_this_memory_off'),
    };

class AnswerMemoriesSheet extends ConsumerStatefulWidget {
  const AnswerMemoriesSheet({super.key, required this.chatId, required this.index});

  final String chatId;
  final int index;

  @override
  ConsumerState<AnswerMemoriesSheet> createState() => _AnswerMemoriesSheetState();
}

class _AnswerMemoriesSheetState extends ConsumerState<AnswerMemoriesSheet> {
  List<AnswerMemory>? _memories;
  String? _error;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final list =
          await ref.read(apiClientProvider).getAnswerMemories(widget.chatId, widget.index);
      if (mounted) setState(() => _memories = list);
    } catch (e) {
      if (!mounted) return;
      final denied = e is DioException && e.response?.statusCode == 403;
      setState(() => _error = denied
          ? L10n.t('memories_used_no_permission')
          : FriendlyError.describeGeneric(e));
    }
  }

  /// Runs [change] on the memory at [i] and shows what became of it.
  Future<void> _change(int i, Future<AnswerMemory?> Function() change) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final changed = await change();
      if (!mounted) return;
      if (changed != null) {
        setState(() => _memories = [...?_memories]..[i] = changed);
      }
    } catch (e) {
      if (mounted) setState(() => _error = FriendlyError.describeGeneric(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _forget(int i) async {
    final memory = _memories![i];
    final sure = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('memory_delete_confirm_title')),
        content: Text(L10n.t('memory_delete_confirm_body_one')),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(false),
            child: Text(L10n.t('cancel')),
          ),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(true),
            style: FilledButton.styleFrom(backgroundColor: MemoTheme.red),
            child: Text(L10n.t('memories_used_forget')),
          ),
        ],
      ),
    );
    if (sure != true || !mounted) return;
    await _change(i, () async {
      await ref.read(apiClientProvider).deleteMemoriesByIds([memory.id]);
      return memory.withState('gone', text: '');
    });
  }

  Future<void> _edit(int i) async {
    final memory = _memories![i];
    final text = await showDialog<String>(
      context: context,
      builder: (_) => _EditMemoryDialog(memory: memory),
    );
    if (text == null || text.isEmpty || text == memory.text || !mounted) return;
    await _change(i, () async {
      final api = ref.read(apiClientProvider);
      if (memory.isFact) {
        await api.updatePinnedFact(memory.id, text);
      } else {
        // A kept conversation is not rewritten. The corrected sentence becomes a
        // fact, and only then the wrong one goes.
        final reason = await api.rememberText(text, chatId: widget.chatId);
        if (reason.isNotEmpty) {
          if (mounted) setState(() => _error = _rememberResult(reason));
          return null;
        }
        await api.deleteMemoriesByIds([memory.id]);
      }
      return memory.withState('edited', text: text);
    });
  }

  void _openSettings() {
    final navigator = Navigator.of(context);
    navigator.pop();
    showDialog<void>(
      context: navigator.context,
      builder: (_) => const SettingsDialog(initialTab: SettingsDialog.memoryTabIndex),
    );
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final memories = _memories;
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(maxHeight: MediaQuery.sizeOf(context).height * 0.75),
        child: Padding(
          padding: const EdgeInsets.fromLTRB(20, 16, 12, 12),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      L10n.t('memories_used_title'),
                      style: Theme.of(context)
                          .textTheme
                          .titleMedium
                          ?.copyWith(fontWeight: FontWeight.w600, color: c.textMain),
                    ),
                  ),
                  IconButton(
                    icon: const Icon(Icons.close, size: 18),
                    color: c.textDim,
                    tooltip: L10n.t('close'),
                    onPressed: () => Navigator.of(context).pop(),
                  ),
                ],
              ),
              Padding(
                padding: const EdgeInsets.only(right: 8, bottom: 12),
                child: Text(
                  L10n.t('memories_used_hint'),
                  style: TextStyle(fontSize: 13, height: 1.4, color: c.textMuted),
                ),
              ),
              if (_error != null)
                Padding(
                  padding: const EdgeInsets.only(right: 8, bottom: 12),
                  child: Text(
                    _error!,
                    style: TextStyle(fontSize: 13, color: MemoTheme.red),
                  ),
                ),
              if (memories == null && _error == null)
                const Padding(
                  padding: EdgeInsets.all(24),
                  child: Center(child: CircularProgressIndicator()),
                ),
              if (memories != null && memories.isEmpty)
                Padding(
                  padding: const EdgeInsets.only(right: 8, bottom: 12),
                  child: Text(
                    L10n.t('memories_used_old'),
                    style: TextStyle(fontSize: 13, color: c.textMain),
                  ),
                ),
              if (memories != null && memories.isNotEmpty)
                Flexible(
                  child: ListView.separated(
                    shrinkWrap: true,
                    padding: const EdgeInsets.only(right: 8),
                    itemCount: memories.length,
                    separatorBuilder: (_, _) => const SizedBox(height: 8),
                    itemBuilder: (_, i) => _MemoryCard(
                      memory: memories[i],
                      busy: _busy,
                      onEdit: () => _edit(i),
                      onForget: () => _forget(i),
                    ),
                  ),
                ),
              const SizedBox(height: 8),
              Align(
                alignment: AlignmentDirectional.centerStart,
                child: TextButton.icon(
                  onPressed: _openSettings,
                  icon: const Icon(Icons.tune, size: 16),
                  label: Text(L10n.t('memories_used_open_settings')),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

String _day(DateTime d) {
  final month = '${d.month}'.padLeft(2, '0');
  final day = '${d.day}'.padLeft(2, '0');
  return L10n.locale == MemoLocale.tr ? '$day.$month.${d.year}' : '${d.year}-$month-$day';
}

class _MemoryCard extends StatelessWidget {
  const _MemoryCard({
    required this.memory,
    required this.busy,
    required this.onEdit,
    required this.onForget,
  });

  final AnswerMemory memory;
  final bool busy;
  final VoidCallback onEdit;
  final VoidCallback onForget;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final date = memory.date;
    final kind = L10n.t(switch (memory.kind) {
      'fact' => 'memories_kind_fact',
      'mail' => 'memories_kind_mail',
      _ => 'memories_kind_conversation',
    });
    final note = switch (memory.state) {
      'changed' => L10n.t('memories_state_changed'),
      'gone' => L10n.t('memories_state_gone'),
      'unknown' => L10n.t('memories_state_unknown'),
      'edited' => L10n.t('memories_state_edited'),
      _ => '',
    };
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 10, 14, 6),
      decoration: BoxDecoration(
        color: c.bgElement,
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: c.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            memory.text.isEmpty ? L10n.t('memories_text_removed') : memory.text,
            maxLines: 8,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(
              fontSize: 14,
              height: 1.4,
              color: memory.isGone ? c.textMuted : c.textMain,
            ),
          ),
          const SizedBox(height: 6),
          Text(
            [
              kind,
              if (date != null) _day(date),
              if (note.isNotEmpty) note,
            ].join(' · '),
            style: TextStyle(fontSize: 12, color: c.textMuted),
          ),
          if (memory.isThere)
            Wrap(
              children: [
                if (memory.kind != 'mail')
                  TextButton(
                    onPressed: busy ? null : onEdit,
                    child: Text(L10n.t('edit')),
                  ),
                TextButton(
                  onPressed: busy ? null : onForget,
                  style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
                  child: Text(L10n.t('memories_used_forget')),
                ),
              ],
            )
          else
            const SizedBox(height: 4),
        ],
      ),
    );
  }
}

class _EditMemoryDialog extends StatefulWidget {
  const _EditMemoryDialog({required this.memory});

  final AnswerMemory memory;

  @override
  State<_EditMemoryDialog> createState() => _EditMemoryDialogState();
}

class _EditMemoryDialogState extends State<_EditMemoryDialog> {
  late final _controller = TextEditingController(text: widget.memory.text);

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: Text(L10n.t('memories_edit_title')),
      content: SizedBox(
        width: 460,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Flexible(
              child: TextField(
                controller: _controller,
                autofocus: true,
                minLines: 2,
                maxLines: 6,
                decoration: const InputDecoration(border: OutlineInputBorder()),
              ),
            ),
            if (!widget.memory.isFact) ...[
              const SizedBox(height: 10),
              Text(
                L10n.t('memories_edit_conversation_hint'),
                style: TextStyle(fontSize: 12, color: MemoTheme.of(context).textMuted),
              ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: Text(L10n.t('cancel')),
        ),
        FilledButton(
          onPressed: () => Navigator.of(context).pop(_controller.text.trim()),
          child: Text(L10n.t('save')),
        ),
      ],
    );
  }
}
