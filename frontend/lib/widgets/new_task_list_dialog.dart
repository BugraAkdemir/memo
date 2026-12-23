import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/chat.dart';
import '../models/task_list.dart';
import '../providers/tasklist_provider.dart';

/// The form for a new task list. It closes only once the list exists and hands
/// it back, with whether the person wants to start it right away; a refusal is
/// shown in the form, and nothing that was typed is lost.
class NewTaskListDialog extends ConsumerStatefulWidget {
  /// Project chats only: a task list works in the folder of its chat.
  final List<ChatSession> chats;
  final String? initialChatId;

  const NewTaskListDialog({
    super.key,
    required this.chats,
    this.initialChatId,
  });

  @override
  ConsumerState<NewTaskListDialog> createState() => _NewTaskListDialogState();
}

class _Item {
  final text = TextEditingController();
  final focus = FocusNode();

  void dispose() {
    text.dispose();
    focus.dispose();
  }
}

class _NewTaskListDialogState extends ConsumerState<NewTaskListDialog> {
  final _title = TextEditingController();
  final _taskMd = TextEditingController();
  final _items = [_Item()];
  late String _chatId = widget.chats.any((c) => c.id == widget.initialChatId)
      ? widget.initialChatId!
      : widget.chats.first.id;
  bool _planned = false;
  bool _missing = false;
  bool _busy = false;
  Object? _error;

  @override
  void dispose() {
    _title.dispose();
    _taskMd.dispose();
    for (final item in _items) {
      item.dispose();
    }
    super.dispose();
  }

  bool get _fromFile => _taskMd.text.trim().isNotEmpty;

  void _addItem() {
    final item = _Item();
    setState(() => _items.add(item));
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted && _items.contains(item)) item.focus.requestFocus();
    });
  }

  void _removeItem(_Item item) {
    setState(() => _items.remove(item));
    // Its field is still on screen until the next frame.
    WidgetsBinding.instance.addPostFrameCallback((_) => item.dispose());
  }

  Future<void> _save({required bool start}) async {
    final path = _taskMd.text.trim();
    final items = [
      for (final item in _items)
        if (item.text.text.trim().isNotEmpty) item.text.text.trim(),
    ];
    if (path.isEmpty && items.isEmpty) {
      setState(() => _missing = true);
      return;
    }
    var title = _title.text.trim();
    if (title.isEmpty && path.isEmpty) title = items.first;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      // A file brings its own mode; the choice is hidden then.
      final list = await ref.read(taskListsProvider.notifier).createTaskList(
            _chatId,
            title,
            path.isEmpty ? items : const [],
            taskMdPath: path.isEmpty ? null : path,
            mode: path.isEmpty && _planned ? 'planlayıcı' : null,
          );
      if (mounted) Navigator.of(context).pop((list, start));
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = e;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final dim = TextStyle(fontSize: 12, color: c.textDim);
    return AlertDialog(
      title: Text(L10n.t('taskloop_new_list')),
      content: SizedBox(
        width: 440,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              const SizedBox(height: 6), // room for the first field's label
              DropdownButtonFormField<String>(
                initialValue: _chatId,
                isExpanded: true,
                decoration: InputDecoration(
                  labelText: L10n.t('tasklist_select_chat'),
                  border: const OutlineInputBorder(),
                  isDense: true,
                ),
                items: [
                  for (final chat in widget.chats)
                    DropdownMenuItem(
                      value: chat.id,
                      child: Text(chat.title, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: _busy
                    ? null
                    : (value) => setState(() => _chatId = value ?? _chatId),
              ),
              const SizedBox(height: 12),
              TextField(
                key: const ValueKey('list-title'),
                controller: _title,
                enabled: !_busy,
                decoration: InputDecoration(
                  labelText: L10n.t('tasklist_title_hint'),
                  border: const OutlineInputBorder(),
                  isDense: true,
                ),
              ),
              const SizedBox(height: 12),
              if (_fromFile)
                Text(L10n.t('tasklist_taskmd_items_from_file'), style: dim)
              else ...[
                for (final (i, item) in _items.indexed) _itemRow(c, i, item),
                TextButton.icon(
                  onPressed: _busy ? null : _addItem,
                  icon: const Icon(Icons.add, size: 16),
                  label: Text(L10n.t('tasklist_add_item')),
                ),
                const SizedBox(height: 8),
                Text(L10n.t('tasklist_mode'), style: dim),
                const SizedBox(height: 4),
                SegmentedButton<bool>(
                  segments: [
                    ButtonSegment(
                        value: false,
                        label: Text(L10n.t('tasklist_mode_worker'))),
                    ButtonSegment(
                        value: true,
                        label: Text(L10n.t('tasklist_mode_planner'))),
                  ],
                  selected: {_planned},
                  showSelectedIcon: false,
                  onSelectionChanged:
                      _busy ? null : (s) => setState(() => _planned = s.first),
                ),
                const SizedBox(height: 4),
                Text(
                  L10n.t(_planned
                      ? 'tasklist_mode_planner_desc'
                      : 'tasklist_mode_worker_desc'),
                  style: dim,
                ),
              ],
              const SizedBox(height: 16),
              TextField(
                key: const ValueKey('list-file'),
                controller: _taskMd,
                enabled: !_busy,
                decoration: InputDecoration(
                  labelText: L10n.t('tasklist_taskmd_path_hint'),
                  helperText: L10n.t('tasklist_taskmd_path_help'),
                  helperMaxLines: 4,
                  border: const OutlineInputBorder(),
                  isDense: true,
                ),
                onChanged: (_) => setState(() {}),
              ),
              if (_error != null) ...[
                const SizedBox(height: 12),
                Text(
                  FriendlyError.describeGeneric(_error!),
                  style: TextStyle(fontSize: 13, color: MemoTheme.red),
                ),
              ],
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: _busy ? null : () => Navigator.of(context).pop(),
          child: Text(L10n.t('cancel')),
        ),
        TextButton(
          onPressed: _busy ? null : () => _save(start: false),
          child: Text(L10n.t('save')),
        ),
        FilledButton(
          onPressed: _busy ? null : () => _save(start: true),
          child: _busy
              ? const SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : Text(L10n.t('tasklist_save_start')),
        ),
      ],
    );
  }

  Widget _itemRow(ThemeColors c, int i, _Item item) => Padding(
        key: ObjectKey(item),
        padding: const EdgeInsets.only(bottom: 8),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Padding(
              padding: const EdgeInsets.only(top: 12, right: 8),
              child: Text('${i + 1}.', style: TextStyle(color: c.textDim)),
            ),
            Expanded(
              child: TextField(
                key: ValueKey('list-item-$i'),
                controller: item.text,
                focusNode: item.focus,
                enabled: !_busy,
                textInputAction: TextInputAction.next,
                decoration: InputDecoration(
                  hintText: L10n.t('tasklist_item_hint'),
                  errorText: i == 0 && _missing
                      ? L10n.t('tasklist_item_required')
                      : null,
                  border: const OutlineInputBorder(),
                  isDense: true,
                ),
                onChanged: (_) {
                  if (_missing) setState(() => _missing = false);
                },
                // Enter goes on to the next item, as in any list.
                onSubmitted: (value) {
                  if (i + 1 < _items.length) {
                    _items[i + 1].focus.requestFocus();
                  } else if (value.trim().isNotEmpty) {
                    _addItem();
                  }
                },
              ),
            ),
            if (_items.length > 1)
              IconButton(
                icon: Icon(Icons.remove_circle_outline,
                    size: 18, color: MemoTheme.red),
                tooltip: L10n.t('tasklist_remove_item'),
                onPressed: _busy ? null : () => _removeItem(item),
              ),
          ],
        ),
      );
}

/// Shows the form. Null when it was left without saving.
Future<(TaskList, bool)?> showNewTaskListDialog(
  BuildContext context, {
  required List<ChatSession> chats,
  String? initialChatId,
}) =>
    showDialog<(TaskList, bool)>(
      context: context,
      // A tap beside the form must not throw away what was typed.
      barrierDismissible: false,
      builder: (_) =>
          NewTaskListDialog(chats: chats, initialChatId: initialChatId),
    );
