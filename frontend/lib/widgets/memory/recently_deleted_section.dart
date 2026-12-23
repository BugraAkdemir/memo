import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/memory_lifecycle.dart';
import '../../providers/chat_provider.dart';

/// Settings › Memory › Recently deleted: every memory that left in the last
/// 30 days (deleted, replaced, tidied up), why, and a way to bring it back or
/// to remove it for good now.
class RecentlyDeletedSection extends ConsumerStatefulWidget {
  /// Called after a restore, so the lists next door reload.
  final VoidCallback? onRestored;

  const RecentlyDeletedSection({super.key, this.onRestored});

  @override
  ConsumerState<RecentlyDeletedSection> createState() =>
      _RecentlyDeletedSectionState();
}

class _RecentlyDeletedSectionState
    extends ConsumerState<RecentlyDeletedSection> {
  static const _pageSize = 50;
  List<DeletedMemory> _items = const [];
  int _total = 0;
  bool _loading = true;
  bool _busy = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load({bool more = false}) async {
    try {
      final page = await ref
          .read(apiClientProvider)
          .listDeletedMemories(
            limit: _pageSize,
            offset: more ? _items.length : 0,
          );
      if (!mounted) return;
      setState(() {
        _items = more ? [..._items, ...page.results] : page.results;
        _total = page.total;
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

  Future<void> _act(Future<int> Function() action, String doneKey) async {
    final messenger = ScaffoldMessenger.of(context);
    setState(() => _busy = true);
    try {
      final n = await action();
      messenger.showSnackBar(
        SnackBar(content: Text(L10n.t(doneKey, {'n': '$n'}))),
      );
      if (mounted) await _load();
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

  Future<void> _restore(DeletedMemory m) => _act(() async {
    final n = await ref.read(apiClientProvider).restoreMemories([m.id]);
    widget.onRestored?.call();
    return n;
  }, 'memory_restored_success');

  Future<void> _purge(DeletedMemory m) async {
    final sure = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: MemoTheme.of(context).bgPanel,
        title: Text(L10n.t('memory_purge_title')),
        content: Text(L10n.t('memory_purge_body')),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(L10n.t('cancel')),
          ),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
            child: Text(L10n.t('memory_purge_btn')),
          ),
        ],
      ),
    );
    if (sure != true || !mounted) return;
    await _act(
      () => ref.read(apiClientProvider).purgeDeletedMemories([m.id]),
      'memory_purged_success',
    );
  }

  String _reason(DeletedMemory m) {
    const known = {'user', 'notes', 'replaced', 'dream', 'merged', 'stale'};
    final when = memoryDate(m.deletedAt);
    if (!known.contains(m.reason)) return when;
    return '$when · ${L10n.t('memory_deleted_reason_${m.reason}')}';
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(
          L10n.t('memory_deleted_title'),
          style: Theme.of(context).textTheme.titleMedium?.copyWith(
            fontWeight: FontWeight.bold,
            color: theme.textMain,
          ),
        ),
        const SizedBox(height: 8),
        Text(
          L10n.t('memory_deleted_hint'),
          style: TextStyle(color: theme.textDim, fontSize: 13),
        ),
        const SizedBox(height: 12),
        if (_loading)
          const Center(child: CircularProgressIndicator())
        else if (_error != null)
          Text(
            '${L10n.t('error')}: $_error',
            style: TextStyle(color: MemoTheme.red, fontSize: 12),
          )
        else if (_items.isEmpty)
          Text(
            L10n.t('memory_deleted_empty'),
            style: TextStyle(color: theme.textDim, fontSize: 13),
          )
        else ...[
          for (final m in _items) _tile(context, m),
          if (_items.length < _total)
            Align(
              alignment: Alignment.centerLeft,
              child: TextButton(
                onPressed: _busy ? null : () => _load(more: true),
                child: Text(L10n.t('memory_conversation_load_more')),
              ),
            ),
        ],
      ],
    );
  }

  Widget _tile(BuildContext context, DeletedMemory m) {
    final theme = MemoTheme.of(context);
    return Container(
      margin: const EdgeInsets.only(bottom: 8),
      padding: const EdgeInsets.fromLTRB(12, 10, 12, 4),
      decoration: BoxDecoration(
        color: theme.bgApp,
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: theme.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            m.text,
            maxLines: 6,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 13, color: theme.textMain),
          ),
          const SizedBox(height: 4),
          Text(
            _reason(m),
            style: TextStyle(fontSize: 11, color: theme.textDim),
          ),
          if (m.replacedBy.isNotEmpty) ...[
            const SizedBox(height: 4),
            Text(
              L10n.t('memory_deleted_replaced_by', {'text': m.replacedBy}),
              maxLines: 3,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12, color: theme.textDim),
            ),
          ],
          Wrap(
            spacing: 4,
            children: [
              TextButton(
                onPressed: _busy ? null : () => _restore(m),
                child: Text(L10n.t('memory_restore_btn')),
              ),
              TextButton(
                onPressed: _busy ? null : () => _purge(m),
                style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
                child: Text(L10n.t('memory_purge_btn')),
              ),
            ],
          ),
        ],
      ),
    );
  }
}
