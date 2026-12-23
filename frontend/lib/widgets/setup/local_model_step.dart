import 'package:flutter/material.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/local_model.dart';
import 'setup_widgets.dart';

/// What the "local model" choice shows: instead of one recommended download it
/// points to the full Model Store (opened as a window) and reports how many chat
/// models are ready, so the user can see the required step is satisfied.
class SetupLocalModelCard extends StatelessWidget {
  final ThemeColors color;
  final bool checking;
  final int chatModelCount;
  final VoidCallback onOpenStore;

  /// The chat model that is being downloaded, or whose download stopped.
  final DownloadProgress? download;
  final VoidCallback? onCancelDownload;
  final VoidCallback? onResumeDownload;

  const SetupLocalModelCard({
    super.key,
    required this.color,
    required this.checking,
    required this.chatModelCount,
    required this.onOpenStore,
    this.download,
    this.onCancelDownload,
    this.onResumeDownload,
  });

  @override
  Widget build(BuildContext context) {
    final ready = chatModelCount > 0;
    return SetupCard(
      color: color,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            L10n.t('setup_store_intro'),
            style: TextStyle(color: color.textDim, fontSize: 12, height: 1.5),
          ),
          const SizedBox(height: 12),
          if (download != null) ...[
            _downloadRow(download!),
            if (ready) const SizedBox(height: 12),
          ],
          if (download != null && !ready)
            const SizedBox.shrink()
          else if (checking)
            Row(
              children: [
                const SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
                const SizedBox(width: 10),
                Text(
                  L10n.t('setup_model_checking'),
                  style: TextStyle(color: color.textDim, fontSize: 12),
                ),
              ],
            )
          else
            Row(
              key: Key(ready ? 'setup_local_ready' : 'setup_local_empty'),
              children: [
                Icon(
                  ready ? Icons.check_circle_outline : Icons.info_outline,
                  size: 18,
                  color: ready ? MemoTheme.green : MemoTheme.warningOrange,
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    ready
                        ? L10n.t('setup_local_have', {
                            'count': '$chatModelCount',
                          })
                        : L10n.t('setup_local_none'),
                    style: TextStyle(
                      color: ready ? MemoTheme.green : color.textDim,
                      fontSize: 13,
                    ),
                  ),
                ),
              ],
            ),
          const SizedBox(height: 14),
          FilledButton.icon(
            key: const Key('setup_open_store'),
            onPressed: onOpenStore,
            icon: const Icon(Icons.storefront_outlined, size: 18),
            label: Text(L10n.t('setup_store_open')),
          ),
        ],
      ),
    );
  }

  Widget _downloadRow(DownloadProgress d) => Column(
    key: const Key('setup_local_downloading'),
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      SetupDownloadProgressRow(progress: d, color: color),
      const SizedBox(height: 8),
      Text(
        d.failed ? d.error! : L10n.t('setup_local_downloading'),
        style: TextStyle(
          color: d.failed ? MemoTheme.red : color.textDim,
          fontSize: 12,
          height: 1.5,
        ),
      ),
      const SizedBox(height: 4),
      Wrap(
        spacing: 8,
        children: [
          if (d.failed && !d.isImport)
            TextButton(
              key: const Key('setup_download_resume'),
              onPressed: onResumeDownload,
              child: Text(L10n.t('download_resume')),
            ),
          TextButton(
            key: const Key('setup_download_cancel'),
            onPressed: onCancelDownload,
            child: Text(
              L10n.t(d.failed ? 'download_discard' : 'cancel_download_2'),
            ),
          ),
        ],
      ),
    ],
  );
}
