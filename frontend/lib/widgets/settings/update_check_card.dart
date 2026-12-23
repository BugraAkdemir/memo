import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/app_update.dart';
import '../../providers/chat_provider.dart';
import '../../providers/update_provider.dart';
import '../update_dialog.dart';
import '../update_prompt.dart';

/// "Check for updates" in Settings > About: says when Memo last looked, whether
/// this version is the newest one, and lets a skipped version be offered again.
class UpdateCheckCard extends ConsumerStatefulWidget {
  const UpdateCheckCard({super.key});

  @override
  ConsumerState<UpdateCheckCard> createState() => _UpdateCheckCardState();
}

class _UpdateCheckCardState extends ConsumerState<UpdateCheckCard> {
  bool _checking = false;
  String? _error;

  /// The answer to the check pressed here; before that the one from the start.
  AppUpdateInfo? _answer;

  Future<void> _check() async {
    setState(() {
      _checking = true;
      _error = null;
    });
    try {
      final info = AppUpdateInfo.fromJson(
        await ref.read(apiClientProvider).checkForUpdate(force: true),
      );
      if (!mounted) return;
      setState(() {
        _checking = false;
        _answer = info;
      });
      await _show(info);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _checking = false;
        _error = FriendlyError.describeGeneric(e);
      });
    }
  }

  /// Opens the window for what is there to update; nothing when up to date.
  Future<void> _show(AppUpdateInfo info) async {
    if (info.available) {
      await showAppUpdateDialog(context, info);
    } else if (info.pendingComponents.isNotEmpty) {
      await showDialog<void>(
        context: context,
        barrierDismissible: false,
        builder: (_) => ComponentUpdateDialog(components: info.pendingComponents),
      );
    }
  }

  static String _two(int n) => n.toString().padLeft(2, '0');

  static String _when(DateTime t) =>
      '${_two(t.day)}.${_two(t.month)}.${t.year} ${_two(t.hour)}:${_two(t.minute)}';

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final info = _answer ?? ref.watch(updateInfoProvider).valueOrNull;
    final skipped = ref.watch(skippedUpdateProvider);
    if (info != null && info.mode == 'system' && info.components.isEmpty) {
      return _panel(theme, [Text(L10n.t('about_update_by_system'))]);
    }

    final String text;
    var color = theme.textMain;
    if (_error != null) {
      text = _error!;
      color = MemoTheme.red;
    } else if (info == null) {
      text = L10n.t('about_update_never');
    } else if (info.available) {
      text = L10n.t('update_versions', {
        'current': info.current,
        'latest': info.latest,
      });
    } else if (info.error.isNotEmpty) {
      text = L10n.t('about_update_check_failed');
      color = MemoTheme.red;
    } else if (info.pendingComponents.isNotEmpty) {
      text = L10n.t('update_components_title');
    } else {
      text = L10n.t('about_update_up_to_date');
    }
    final checkedAt = info?.checkedAt;
    final offered = info != null &&
            _error == null &&
            (info.available || info.pendingComponents.isNotEmpty)
        ? info
        : null;
    final skippedThis = info != null &&
        info.available &&
        !info.required &&
        skipped.isNotEmpty &&
        skipped == info.latest;

    return _panel(theme, [
      Text(
        text,
        style: TextStyle(fontWeight: FontWeight.w600, color: color),
      ),
      if (checkedAt != null) ...[
        const SizedBox(height: 4),
        Text(
          L10n.t('about_update_checked_at', {'when': _when(checkedAt)}),
          style: TextStyle(fontSize: 12, color: theme.textDim),
        ),
      ],
      if (skippedThis) ...[
        const SizedBox(height: 8),
        Text(
          L10n.t('about_update_skipped', {'version': skipped}),
          style: TextStyle(fontSize: 13, color: theme.textDim),
        ),
        TextButton(
          onPressed: () => ref.read(skippedUpdateProvider.notifier).clear(),
          child: Text(L10n.t('about_update_unskip')),
        ),
      ],
      const SizedBox(height: 12),
      Wrap(
        spacing: 8,
        runSpacing: 8,
        children: [
          OutlinedButton.icon(
            onPressed: _checking ? null : _check,
            icon: _checking
                ? const SizedBox(
                    width: 16,
                    height: 16,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : const Icon(Icons.refresh_rounded, size: 18),
            label: Text(L10n.t('about_update_check')),
          ),
          if (offered != null)
            FilledButton(
              onPressed: () => _show(offered),
              child: Text(L10n.t('about_update_show')),
            ),
        ],
      ),
    ]);
  }

  Widget _panel(ThemeColors theme, List<Widget> children) => Container(
        padding: const EdgeInsets.all(16),
        decoration: BoxDecoration(
          color: theme.bgPanel,
          borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
          border: Border.all(color: theme.borderSoft),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: children,
        ),
      );
}
