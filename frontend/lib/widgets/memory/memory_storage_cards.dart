import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/gpu_info.dart';
import '../../providers/chat_provider.dart';

/// Export and import of the memories alone (the full backup is in Settings ›
/// Backup).
class MemoryTransferCard extends ConsumerStatefulWidget {
  /// Called after an import, so the lists reload.
  final VoidCallback? onChanged;

  const MemoryTransferCard({super.key, this.onChanged});

  @override
  ConsumerState<MemoryTransferCard> createState() => _MemoryTransferCardState();
}

class _MemoryTransferCardState extends ConsumerState<MemoryTransferCard> {
  bool _busy = false;

  /// Runs one action and shows what it returns, or why it failed.
  Future<void> _run(Future<String?> Function() action) async {
    final messenger = ScaffoldMessenger.of(context);
    setState(() => _busy = true);
    String? message;
    try {
      message = await action();
    } on DioException catch (e) {
      message = e.response?.statusCode == 400
          ? L10n.t('memory_transfer_not_export')
          : '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}';
    } on FormatException {
      message = L10n.t('memory_transfer_not_export');
    } catch (e) {
      message = '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}';
    } finally {
      if (mounted) setState(() => _busy = false);
    }
    if (message != null) {
      messenger.showSnackBar(SnackBar(content: Text(message)));
    }
  }

  Future<String?> _export() async {
    final data = await ref.read(apiClientProvider).exportMemories();
    final saved = await FilePicker.saveFile(
      dialogTitle: L10n.t('memory_transfer_export'),
      fileName: 'memo_memories.json',
      bytes: Uint8List.fromList(data),
      type: FileType.any,
    );
    if (saved == null) return null;
    // Not a file:// path on Android or in a browser.
    final where = saved.scheme == 'file' ? saved.toFilePath() : '$saved';
    return L10n.t('memory_transfer_exported', {'path': where});
  }

  Future<String?> _import() async {
    final api = ref.read(apiClientProvider);
    final picked = await FilePicker.pickFile(
      dialogTitle: L10n.t('memory_transfer_import'),
      type: FileType.any,
    );
    if (picked == null) return null;
    final text = utf8.decode(await picked.readAsBytes());
    final res = await api.importMemories(text);
    widget.onChanged?.call();
    return L10n.t('memory_transfer_imported', {
          'added': '${res.imported}',
          'skipped': '${res.skipped}',
        }) +
        (res.failed == 0
            ? ''
            : L10n.t('memory_transfer_failed_rows', {'n': '${res.failed}'}));
  }

  @override
  Widget build(BuildContext context) {
    return _Card(
      title: L10n.t('memory_transfer_title'),
      hint: L10n.t('memory_transfer_hint'),
      actions: [
        OutlinedButton.icon(
          icon: const Icon(Icons.file_download_outlined, size: 18),
          label: Text(L10n.t('memory_transfer_export')),
          onPressed: _busy ? null : () => _run(_export),
        ),
        OutlinedButton.icon(
          icon: const Icon(Icons.file_upload_outlined, size: 18),
          label: Text(L10n.t('memory_transfer_import')),
          onPressed: _busy ? null : () => _run(_import),
        ),
      ],
    );
  }
}

/// "Clear memory": asks whether only the chat history goes (it can be
/// restored) or everything (it cannot, and is asked for twice).
class ClearMemoryCard extends ConsumerWidget {
  final MemoryStats? stats;
  final VoidCallback? onChanged;

  const ClearMemoryCard({super.key, this.stats, this.onChanged});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    return _Card(
      title: L10n.t('clear_memory_title'),
      hint: L10n.t('memory_clear_hint'),
      actions: [
        OutlinedButton.icon(
          icon: const Icon(Icons.delete_sweep, size: 18),
          label: Text(L10n.t('clear_memory')),
          style: OutlinedButton.styleFrom(
            foregroundColor: MemoTheme.red,
            side: BorderSide(color: MemoTheme.red),
          ),
          onPressed: () => _clear(context, ref),
        ),
      ],
    );
  }

  Future<void> _clear(BuildContext context, WidgetRef ref) async {
    final messenger = ScaffoldMessenger.of(context);
    final api = ref.read(apiClientProvider);
    final everything = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: MemoTheme.of(ctx).bgPanel,
        title: Text(L10n.t('clear_memory_title')),
        content: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (stats != null)
                Text(
                  L10n.t('memory_clear_choose', {
                    'total': '${stats!.count}',
                    'facts': '${stats!.explicitCount}',
                  }),
                ),
              ListTile(
                contentPadding: EdgeInsets.zero,
                leading: const Icon(Icons.history),
                title: Text(L10n.t('memory_clear_history')),
                subtitle: Text(L10n.t('memory_clear_history_desc')),
                onTap: () => Navigator.pop(ctx, false),
              ),
              ListTile(
                contentPadding: EdgeInsets.zero,
                leading: Icon(Icons.delete_forever, color: MemoTheme.red),
                title: Text(
                  L10n.t('memory_clear_everything'),
                  style: TextStyle(color: MemoTheme.red),
                ),
                subtitle: Text(L10n.t('memory_clear_everything_desc')),
                onTap: () => Navigator.pop(ctx, true),
              ),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: Text(L10n.t('cancel')),
          ),
        ],
      ),
    );
    if (everything == null || !context.mounted) return;
    if (everything && !await _reallyEverything(context)) return;
    try {
      if (everything) {
        await api.clearAllMemory();
      } else {
        await api.clearMemoryHistory();
      }
      messenger.showSnackBar(SnackBar(content: Text(L10n.t('memory_cleared'))));
      onChanged?.call();
    } catch (e) {
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}',
          ),
        ),
      );
    }
  }

  Future<bool> _reallyEverything(BuildContext context) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: MemoTheme.of(ctx).bgPanel,
        title: Text(L10n.t('memory_clear_everything')),
        content: Text(L10n.t('clear_memory_confirm_ext')),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(L10n.t('cancel')),
          ),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
            child: Text(L10n.t('delete')),
          ),
        ],
      ),
    );
    return confirmed == true;
  }
}

class _Card extends StatelessWidget {
  final String title;
  final String hint;
  final List<Widget> actions;

  const _Card({required this.title, required this.hint, required this.actions});

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            title,
            style: TextStyle(
              fontSize: 14,
              fontWeight: FontWeight.w600,
              color: c.textMain,
            ),
          ),
          const SizedBox(height: 4),
          Text(hint, style: TextStyle(fontSize: 13, color: c.textDim)),
          const SizedBox(height: 12),
          Wrap(spacing: 8, runSpacing: 8, children: actions),
        ],
      ),
    );
  }
}
