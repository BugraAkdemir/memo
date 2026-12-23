import 'package:flutter/material.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/curated_models.dart';
import '../../models/gpu_info.dart';
import '../../models/local_model.dart';
import 'setup_widgets.dart';

/// What the "on this computer" choice shows: one model that suits this computer,
/// to be had with one tap, and the Model Store (opened as a window) for everybody
/// who wants to choose. Once chat models are there it says how many, so the user
/// can see that the required step is satisfied.
class SetupLocalModelCard extends StatelessWidget {
  final ThemeColors color;
  final bool checking;
  final int chatModelCount;
  final VoidCallback onOpenStore;

  /// The chat model that is being downloaded, or whose download stopped.
  final DownloadProgress? download;
  final VoidCallback? onCancelDownload;
  final VoidCallback? onResumeDownload;

  /// The one model to begin with here, null while the hardware is not known yet.
  final CuratedModel? recommended;
  final GPUInfo gpu;

  /// The recommended download is being asked for.
  final bool startingDownload;

  /// Why it could not be started.
  final String? startError;
  final VoidCallback? onDownloadRecommended;

  const SetupLocalModelCard({
    super.key,
    required this.color,
    required this.checking,
    required this.chatModelCount,
    required this.onOpenStore,
    this.download,
    this.onCancelDownload,
    this.onResumeDownload,
    this.recommended,
    this.gpu = const GPUInfo(),
    this.startingDownload = false,
    this.startError,
    this.onDownloadRecommended,
  });

  @override
  Widget build(BuildContext context) {
    final ready = chatModelCount > 0;
    final offer = ready || download != null || checking ? null : recommended;
    return SetupCard(
      color: color,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (offer != null) ...[
            _recommendation(offer),
            const SizedBox(height: 14),
          ] else ...[
            Text(
              L10n.t('setup_store_intro'),
              style: TextStyle(color: color.textDim, fontSize: 12, height: 1.5),
            ),
            const SizedBox(height: 12),
          ],
          if (download != null) ...[
            _downloadRow(download!),
            if (ready) const SizedBox(height: 12),
          ],
          if (offer != null || (download != null && !ready))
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
          if (offer == null) const SizedBox(height: 14),
          OutlinedButton.icon(
            key: const Key('setup_open_store'),
            onPressed: onOpenStore,
            icon: const Icon(Icons.storefront_outlined, size: 18),
            label: Text(
              L10n.t(offer == null ? 'setup_store_open' : 'setup_store_other'),
            ),
          ),
        ],
      ),
    );
  }

  Widget _recommendation(CuratedModel model) {
    final dim = TextStyle(color: color.textDim, fontSize: 12, height: 1.5);
    return Column(
      key: const Key('setup_local_recommended'),
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(L10n.t('setup_local_recommended'), style: dim),
        const SizedBox(height: 4),
        Text(
          model.name,
          style: TextStyle(
            color: color.textMain,
            fontSize: 16,
            fontWeight: FontWeight.w600,
          ),
        ),
        const SizedBox(height: 4),
        Text(model.desc, style: dim),
        Text(
          L10n.t('setup_local_recommended_size', {
            'size': model.sizeFormatted,
            'minutes': '${downloadMinutes(model.approxBytes)}',
          }),
          style: dim,
        ),
        Text(hardwareFit(model.approxBytes, gpu).label, style: dim),
        if (hardwareKnown(gpu) && !localAnswersWell(gpu)) ...[
          const SizedBox(height: 8),
          Text(
            L10n.t('setup_local_weak'),
            key: const Key('setup_local_weak'),
            style: TextStyle(
              color: MemoTheme.warningOrange,
              fontSize: 12,
              height: 1.5,
            ),
          ),
        ],
        if (startError != null) ...[
          const SizedBox(height: 8),
          Text(startError!, style: TextStyle(color: MemoTheme.red)),
        ],
        const SizedBox(height: 12),
        FilledButton.icon(
          key: const Key('setup_download_recommended'),
          onPressed: startingDownload ? null : onDownloadRecommended,
          icon: startingDownload
              ? const SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : const Icon(Icons.download_outlined, size: 18),
          label: Text(L10n.t('setup_local_download')),
        ),
      ],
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
