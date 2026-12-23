import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/local_model.dart';
import '../../providers/chat_provider.dart';
import '../../providers/models_provider.dart';
import '../../widgets/model_config_dialog.dart';
import '../../widgets/server_file_browser_dialog.dart';
import '../../core/friendly_error.dart';
import '../../widgets/error_retry.dart';

// ─── My Models tab (unchanged design) ────────────────────────────

class MyModelsTab extends ConsumerWidget {
  const MyModelsTab({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final localAsync = ref.watch(localModelsProvider);

    return localAsync.when(
      loading: () => const Center(child: CircularProgressIndicator()),
      error: (e, _) => Center(
        child: ErrorRetryLine(
          error: e,
          onRetry: () => ref.invalidate(localModelsProvider),
        ),
      ),
      data: (models) => Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(28, 20, 28, 8),
            child: Row(
              mainAxisAlignment: MainAxisAlignment.spaceBetween,
              children: [
                Text(
                  L10n.t('local_models'),
                  style: TextStyle(
                      fontSize: 15,
                      fontWeight: FontWeight.w600,
                      color: c.textMain),
                ),
                TextButton.icon(
                  icon: const Icon(Icons.file_upload_outlined, size: 16),
                  label: Text(L10n.t('import_model')),
                  onPressed: () => _import(context, ref),
                ),
              ],
            ),
          ),
          Expanded(
            child: models.isEmpty
                ? const _EmptyModels()
                : ListView.separated(
                    padding: const EdgeInsets.fromLTRB(28, 8, 28, 28),
                    itemCount: models.length,
                    separatorBuilder: (_, i) => const SizedBox(height: 10),
                    itemBuilder: (ctx, i) =>
                        _LocalModelCard(model: models[i]),
                  ),
          ),
        ],
      ),
    );
  }

  Future<void> _import(BuildContext context, WidgetRef ref) async {
    final messenger = ScaffoldMessenger.of(context);
    final path = await showServerFileBrowserDialog(context, mode: ServerBrowseMode.file);
    if (path == null) return;
    try {
      final api = ref.read(apiClientProvider);
      await api.importModel(path);
      ref.invalidate(localModelsProvider);
      ref.invalidate(downloadProgressProvider);
      // On the same disk it is there at once; from another one it is copied, and
      // the row above the list shows how far that is.
      final copying =
          (await api.getDownloadProgress()).any((d) => d.isImport && d.running);
      messenger.showSnackBar(SnackBar(
          content: Text(L10n.t(copying ? 'importing_model' : 'import_success'))));
    } catch (e) {
      messenger.showSnackBar(SnackBar(
          content:
              Text(L10n.t('import_error', {'e': FriendlyError.describeGeneric(e)}))));
    }
  }
}

class _EmptyModels extends StatelessWidget {
  const _EmptyModels();

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    Widget step(int n, String text) => Padding(
          padding: const EdgeInsets.symmetric(vertical: 6),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Container(
                width: 24,
                height: 24,
                alignment: Alignment.center,
                decoration: BoxDecoration(
                  color: MemoTheme.accentMuted,
                  shape: BoxShape.circle,
                ),
                child: Text('$n',
                    style: TextStyle(
                        fontSize: 12,
                        fontWeight: FontWeight.w700,
                        color: MemoTheme.accent)),
              ),
              const SizedBox(width: 12),
              Text(text, style: TextStyle(fontSize: 14, color: c.textMuted)),
            ],
          ),
        );

    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(Icons.inventory_2_outlined, size: 40, color: c.textDim),
          const SizedBox(height: 16),
          Text(L10n.t('empty_models_intro'),
              style: TextStyle(
                  fontSize: 16,
                  fontWeight: FontWeight.w600,
                  color: c.textMain)),
          const SizedBox(height: 12),
          step(1, L10n.t('empty_step_download')),
          step(2, L10n.t('empty_step_start')),
          step(3, L10n.t('empty_step_chat')),
        ],
      ),
    );
  }
}

class _LocalModelCard extends ConsumerWidget {
  final LocalModel model;
  const _LocalModelCard({required this.model});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final status = ref.watch(modelStatusProvider).valueOrNull;
    final embStatus = ref.watch(embeddingStatusProvider).valueOrNull;
    // The whole path: a name can carry the folder it has in its repository, and
    // two repositories can use the same name.
    final running =
        (status?.running == true && status?.modelPath == model.path) ||
            (embStatus?.running == true && embStatus?.modelPath == model.path);
    final starting = !model.isEmbedding &&
        (status?.starting ?? '').isNotEmpty &&
        status?.modelPath == model.path;
    final installed =
        ref.watch(llamaInstalledProvider).valueOrNull ?? false;

    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(
            color:
                running ? MemoTheme.accent.withValues(alpha: 0.5) : c.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  model.filename,
                  style: TextStyle(
                      fontWeight: FontWeight.w600,
                      fontSize: 14,
                      color: c.textMain),
                  overflow: TextOverflow.ellipsis,
                ),
              ),
              if (running) ...[
                _RunningDot(),
                const SizedBox(width: 8),
              ],
              IconButton(
                icon: const Icon(Icons.delete_outline, size: 18),
                color: MemoTheme.red,
                padding: EdgeInsets.zero,
                constraints: const BoxConstraints(),
                onPressed: () => _confirmDelete(context, ref),
              ),
            ],
          ),
          const SizedBox(height: 2),
          Text(
            model.repoId.isNotEmpty ? model.repoId : model.path,
            style: TextStyle(fontSize: 11, color: c.textDim),
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
          ),
          const SizedBox(height: 10),
          Row(
            crossAxisAlignment: CrossAxisAlignment.center,
            children: [
              Flexible(
                child: Wrap(
                  spacing: 6,
                  runSpacing: 4,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    _Pill(
                      text: model.isEmbedding
                          ? L10n.t('kind_memory')
                          : L10n.t('kind_chat'),
                    ),
                    _Pill(text: model.sizeFormatted),
                    if (model.missingParts > 0)
                      _Pill(
                        text: L10n.t('model_parts_missing',
                            {'n': '${model.missingParts}'}),
                        highlight: true,
                      ),
                    if (model.supportsTools)
                      _Pill(
                        text: L10n.t('tools'),
                        icon: Icons.build_outlined,
                        highlight: true,
                      ),
                    if (model.supportsVision || model.isVision)
                      _Pill(
                        text: L10n.t('vision_3'),
                        icon: Icons.visibility_outlined,
                        highlight: true,
                      ),
                    if (model.supportsCode)
                      _Pill(
                        text: L10n.t('code'),
                        icon: Icons.code,
                        highlight: true,
                      ),
                  ],
                ),
              ),
              const SizedBox(width: 12),
              if (starting) ...[
                Tooltip(
                  message: L10n.t('model_starting_status', {
                    'name': model.filename,
                  }),
                  child: SizedBox(
                    width: 16,
                    height: 16,
                    child: CircularProgressIndicator(
                      strokeWidth: 2,
                      color: MemoTheme.accent,
                    ),
                  ),
                ),
                const SizedBox(width: 10),
              ],
              // A model that is still loading can be stopped as well.
              running || starting
                  ? OutlinedButton(
                      onPressed: () async {
                        final api = ref.read(apiClientProvider);
                        try {
                          if (model.isEmbedding) {
                            await api.stopEmbeddingModel();
                          } else {
                            await api.stopModel();
                          }
                        } catch (e) {
                          ref.read(errorMessageProvider.notifier).state =
                              FriendlyError.describeGeneric(e);
                        }
                        ref.invalidate(
                          model.isEmbedding
                              ? embeddingStatusProvider
                              : modelStatusProvider,
                        );
                      },
                      style: OutlinedButton.styleFrom(
                        foregroundColor: MemoTheme.red,
                        side: BorderSide(color: MemoTheme.red),
                        minimumSize: const Size(0, 34),
                        padding: const EdgeInsets.symmetric(horizontal: 16),
                      ),
                      child: Text(L10n.t('stop_model'),
                          style: const TextStyle(fontSize: 12)),
                    )
                  : model.missingParts > 0
                  ? ElevatedButton(
                      onPressed: model.repoId.isEmpty
                          ? null
                          : () => _resumeDownload(
                                context,
                                ref,
                                model.repoId,
                                model.filename,
                              ),
                      style: ElevatedButton.styleFrom(
                        minimumSize: const Size(0, 34),
                        padding: const EdgeInsets.symmetric(horizontal: 16),
                      ),
                      child: Text(L10n.t('download_the_rest'),
                          style: const TextStyle(fontSize: 12)),
                    )
                  : ElevatedButton(
                      onPressed: !installed
                          ? null
                          : () => showDialog(
                                context: context,
                                builder: (_) =>
                                    ModelConfigDialog(model: model),
                              ),
                      style: ElevatedButton.styleFrom(
                        minimumSize: const Size(0, 34),
                        padding: const EdgeInsets.symmetric(horizontal: 16),
                      ),
                      child: Text(
                        model.isEmbedding
                            ? L10n.t('start_embedding')
                            : L10n.t('start_model'),
                        style: const TextStyle(fontSize: 12),
                      ),
                    ),
            ],
          ),
        ],
      ),
    );
  }

  Future<void> _confirmDelete(BuildContext context, WidgetRef ref) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('delete_model_title')),
        content: Text(
            L10n.t('delete_model_confirm_name', {'name': model.filename})),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: Text(L10n.t('cancel'))),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
            child: Text(L10n.t('delete')),
          ),
        ],
      ),
    );
    if (confirmed == true) {
      ref.read(localModelsProvider.notifier).deleteModel(model.path);
    }
  }
}

class _RunningDot extends StatelessWidget {
  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
      decoration: BoxDecoration(
        color: MemoTheme.green.withValues(alpha: 0.12),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Container(
            width: 6,
            height: 6,
            decoration: BoxDecoration(
                color: MemoTheme.green, shape: BoxShape.circle),
          ),
          const SizedBox(width: 5),
          Text(L10n.t('running_now'),
              style: TextStyle(
                  fontSize: 10,
                  fontWeight: FontWeight.w600,
                  color: MemoTheme.green)),
        ],
      ),
    );
  }
}

/// Starts a download again; the backend continues it where it stopped.
Future<void> _resumeDownload(
    BuildContext context, WidgetRef ref, String repoId, String filename,
    {int expectedSize = 0}) async {
  final errors = ref.read(errorMessageProvider.notifier);
  try {
    await ref
        .read(apiClientProvider)
        .downloadModel(repoId, filename, expectedSize: expectedSize);
  } catch (e) {
    errors.state =
        L10n.t('download_failed_e', {'e': FriendlyError.describeGeneric(e)});
    return;
  }
  if (context.mounted) ref.invalidate(downloadProgressProvider);
}

// ─── Download banner ──────────────────────────────────────────────

/// Stacks one banner per in-flight (or errored) download — several files
/// can now download at once (e.g. the setup wizard's chat + memory model).
class DownloadBanner extends ConsumerWidget {
  const DownloadBanner({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final downloads = ref.watch(downloadProgressProvider).valueOrNull ?? [];

    ref.listen(downloadProgressProvider, (prev, next) {
      final prevActive = {
        for (final p in prev?.valueOrNull ?? const <DownloadProgress>[])
          if (p.active) '${p.repoId}/${p.filename}': p,
      };
      final nextByKey = {
        for (final p in next.valueOrNull ?? const <DownloadProgress>[])
          '${p.repoId}/${p.filename}': p,
      };
      for (final key in prevActive.keys) {
        final now = nextByKey[key];
        final nowActive = now?.active ?? false;
        final nowError = now?.error;
        if (!nowActive && (nowError == null || nowError.isEmpty)) {
          ref.invalidate(localModelsProvider);
          break;
        }
      }
    });

    final visible = downloads.where((p) => p.active || p.error != null).toList();
    if (visible.isEmpty) return const SizedBox.shrink();

    return Column(
      children: [for (final p in visible) _DownloadBannerRow(progress: p)],
    );
  }
}

class _DownloadBannerRow extends ConsumerWidget {
  final DownloadProgress progress;
  const _DownloadBannerRow({required this.progress});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final failed = progress.failed;
    final color = failed ? MemoTheme.red : MemoTheme.accent;
    final percent = '${progress.percent.toStringAsFixed(0)}%';

    return Container(
      padding: const EdgeInsets.fromLTRB(28, 12, 28, 12),
      decoration: BoxDecoration(
        color: failed ? MemoTheme.red.withValues(alpha: 0.08) : c.bgPanel,
        border: Border(
          bottom: BorderSide(
            color: failed ? MemoTheme.red.withValues(alpha: 0.35) : c.borderSoft,
          ),
        ),
      ),
      child: Row(
        children: [
          Icon(
            progress.isImport
                ? Icons.file_copy_outlined
                : Icons.cloud_download_outlined,
            size: 18,
            color: color,
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Expanded(
                      child: Text(
                        progress.filename,
                        style: TextStyle(
                            fontSize: 13,
                            fontWeight: FontWeight.w600,
                            color: c.textMain),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                    ),
                    const SizedBox(width: 12),
                    Text(
                      failed
                          ? L10n.t('download_stopped_at', {'percent': percent})
                          : '$percent${progress.speed.isNotEmpty ? ' · ${progress.speed}' : ''}',
                      style: TextStyle(
                          fontSize: 12,
                          fontWeight: FontWeight.w600,
                          color: color),
                    ),
                  ],
                ),
                if (failed)
                  Padding(
                    padding: const EdgeInsets.only(top: 4),
                    child: Text(
                      progress.error!,
                      style: TextStyle(
                          fontSize: 12, color: c.textMain, height: 1.3),
                    ),
                  )
                else ...[
                  const SizedBox(height: 6),
                  ClipRRect(
                    borderRadius: BorderRadius.circular(999),
                    child: LinearProgressIndicator(
                      value: progress.totalBytes > 0
                          ? progress.percent / 100.0
                          : null,
                      minHeight: 4,
                      backgroundColor: c.bgElement,
                      valueColor: AlwaysStoppedAnimation(MemoTheme.accent),
                    ),
                  ),
                ],
                // Under the text, not beside it: on a phone there is no room.
                if (failed && !progress.isImport)
                  Padding(
                    padding: const EdgeInsets.only(top: 8),
                    child: OutlinedButton.icon(
                      key: const Key('download_resume'),
                      onPressed: () => _resumeDownload(
                        context,
                        ref,
                        progress.repoId,
                        progress.filename,
                        expectedSize: progress.totalBytes,
                      ),
                      icon: const Icon(Icons.play_arrow_rounded, size: 16),
                      label: Text(L10n.t('download_resume')),
                    ),
                  ),
              ],
            ),
          ),
          const SizedBox(width: 8),
          IconButton(
            onPressed: () async {
              await ref
                  .read(apiClientProvider)
                  .cancelDownload(progress.repoId, progress.filename);
              if (context.mounted) ref.invalidate(downloadProgressProvider);
            },
            icon: const Icon(Icons.close_rounded, size: 18),
            tooltip: L10n.t(failed ? 'download_discard' : 'cancel_download_2'),
            color: c.textDim,
            style: IconButton.styleFrom(
              minimumSize: const Size(32, 32),
              padding: EdgeInsets.zero,
            ),
          ),
        ],
      ),
    );
  }
}

// ─── Pill widget (reused in My Models) ───────────────────────────

class _Pill extends StatelessWidget {
  final String text;
  final IconData? icon;
  final bool highlight;
  const _Pill({required this.text, this.icon, this.highlight = false});

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
      decoration: BoxDecoration(
        color: highlight ? MemoTheme.accent.withValues(alpha: 0.12) : c.bgElement,
        borderRadius: BorderRadius.circular(6),
        border: highlight
            ? Border.all(color: MemoTheme.accent.withValues(alpha: 0.4))
            : null,
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (icon != null) ...[
            Icon(icon, size: 12, color: highlight ? MemoTheme.accent : c.textMuted),
            const SizedBox(width: 5),
          ],
          Text(
            text,
            style: TextStyle(
              fontSize: 11,
              fontWeight: FontWeight.w500,
              color: highlight ? MemoTheme.accent : c.textMuted,
            ),
          ),
        ],
      ),
    );
  }
}
