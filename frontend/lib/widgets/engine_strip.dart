import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:path/path.dart' as p;

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/system_install.dart';
import '../core/theme.dart';
import '../models/local_model.dart';
import '../models/model_display.dart';
import '../models/provider_config.dart';
import '../models/provider_models.dart';
import '../providers/chat_provider.dart';
import '../providers/models_provider.dart';
import '../providers/agent_provider.dart';
import 'agent/auto_approve.dart';
import 'context_ring.dart';
import 'mood_gauge.dart';
import 'orchestra_config_dialog.dart';
import 'svg_icon.dart';
import '../providers/mood_provider.dart';
import '../providers/orchestra_provider.dart';
import '../providers/provider_provider.dart';
import '../providers/settings_provider.dart';

/// Signature element: a calm, always-present strip at the foot of the content
/// area showing Memo's live "engine" — which chat model and memory (embedding)
/// model are running — with one-tap stop. Surfaces state that used to be buried
/// inside the model screen, so you always know what's powering your chat.
class EngineStrip extends ConsumerWidget {
  /// Jump to the Models tab (used when nothing is running yet). Null for an
  /// account that may not open it: the strip then only says what is the case.
  final VoidCallback? onOpenModels;
  const EngineStrip({super.key, required this.onOpenModels});

  String _fileName(String path) {
    final name = p.basename(path);
    return name.isEmpty ? path : name;
  }

  Future<void> _stopChatModel(WidgetRef ref) async {
    try {
      await ref.read(apiClientProvider).stopModel();
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          FriendlyError.describeGeneric(e);
    }
    ref.invalidate(modelStatusProvider);
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final status = ref.watch(modelStatusProvider).valueOrNull;
    final emb = ref.watch(embeddingStatusProvider).valueOrNull;

    final chatRunning = status?.running ?? false;
    final startingModel = status?.starting ?? '';
    final nextModel = status?.nextModel ?? '';
    // A server started outside Memo has a name but no file.
    final modelPath = status?.modelPath ?? '';
    final chatModelName = modelPath.isEmpty
        ? (status?.modelName ?? '')
        : _fileName(modelPath);
    final embRunning = emb?.running ?? false;
    final memoryEnabled = ref.watch(memoryEnabledProvider).valueOrNull ?? false;
    final hasEmbeddingModel =
        (ref.watch(localModelsProvider).valueOrNull ?? []).any((m) => m.isEmbedding);
    final activeDownloads = (ref.watch(downloadProgressProvider).valueOrNull ?? [])
        .where((d) => d.active && (d.error == null || d.error!.isEmpty))
        .toList();
    final activeProviderType =
        ref.watch(activeProviderTypeProvider).valueOrNull ?? '';
    final isApiProvider =
        activeProviderType.isNotEmpty && activeProviderType != 'local';
    // The active chat's own CLI provider (Claude Code, ...) — takes
    // priority in the strip's first slot over the app-wide model/provider,
    // since it's what that chat actually sends to.
    final cliType = ref.watch(activeChatCLIProviderProvider).valueOrNull ?? '';
    final isCLIChat = cliType.isNotEmpty;
    // The first slot names what ANSWERS. A local model that is loaded while a
    // provider answers gets its own, clearly different entry after it.
    final localBesideOther = chatRunning && (isCLIChat || isApiProvider);
    final localIsIdle =
        isCLIChat || activeProviderType != kAutoRouteProviderName;

    // Code Mode's plan/auto/build sub-mode for the active chat — shown here
    // (not in agent_screen.dart's own header, where it used to live) so
    // it's visible from any screen, right next to the rest of the "what's
    // currently running" strip. Ctrl+Tab cycles it (chat_input.dart);
    // tapping this chip does the same.
    final activeChatId = ref.watch(activeChatIdProvider).valueOrNull ?? '';
    final codeModeOn = activeChatId.isEmpty
        ? false
        : ref.watch(chatCodeModeProvider(activeChatId)).valueOrNull?.enabled ?? false;
    final codeSubMode = !codeModeOn
        ? null
        : ref.watch(chatCodeSubModeProvider(activeChatId)).valueOrNull?.subMode ?? 'auto';

    // Whether the strip's first "slot" (chat model / API provider / offline
    // hint) rendered anything, and whether the second slot (embedding
    // model / memory warning) did — used to decide when a divider actually
    // has two neighbors to separate instead of leaving a stray line (or, as
    // reported, no gap at all) next to empty space.
    final firstSlotHasContent = isCLIChat ||
        isApiProvider ||
        chatRunning ||
        startingModel.isNotEmpty ||
        nextModel.isNotEmpty ||
        !embRunning;
    final secondSlotHasContent = embRunning || memoryEnabled;

    return Container(
      height: MemoTheme.design.shadows ? 40 : 30,
      // A floating rounded pill in floating designs; a flush, top-bordered bar
      // in the others (without a line in the page design, which has no panels).
      margin: c.floating
          ? const EdgeInsets.fromLTRB(12, 0, 12, 8)
          : EdgeInsets.zero,
      padding: const EdgeInsets.symmetric(horizontal: 20),
      clipBehavior: c.floating ? Clip.antiAlias : Clip.none,
      decoration: c.floating
          ? BoxDecoration(
              color: c.bgPanel,
              borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
              border: Border.all(color: c.borderSoft),
              boxShadow: MemoTheme.shadowLg,
            )
          : MemoTheme.design.messages == MessageLayout.page
          ? BoxDecoration(color: c.bgApp)
          : BoxDecoration(
              color: c.bgPanel,
              border: Border(top: BorderSide(color: c.borderSoft)),
            ),
      child: Row(
        children: [
          // The indicator set grows with however many of these are active
          // at once (chat model, memory, downloads, auto-permission,
          // Orchestra, mood) plus their dividers, with no upper bound — fine
          // at desktop widths, but a plain Row here overflowed by ~300px on
          // a phone-width viewport (RenderFlex assertion, confirmed live at
          // 375px). Scroll horizontally instead of erroring/clipping;
          // Expanded (not Spacer, which needs bounded width and doesn't
          // work inside a scrollable) still pins "Open Models" to the right
          // edge on wide screens exactly as before.
          Expanded(
            child: SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: Row(
                children: [
                  if (isCLIChat)
                    _CLIModeIndicator(cliType: cliType)
                  else if (isApiProvider)
                    _ApiProviderIndicator(
                      providerName: activeProviderType,
                      providers:
                          ref.watch(providerListProvider).valueOrNull ?? const [],
                    )
                  else if (startingModel.isNotEmpty)
                    _StartingIndicator(name: startingModel)
                  else if (chatRunning)
                    _LiveIndicator(
                      icon: Icons.memory,
                      label: chatModelName,
                      onStop: () => _stopChatModel(ref),
                    )
                  else if (nextModel.isNotEmpty)
                    _OfflineHint(
                      title: nextModel,
                      action: L10n.t('engine_starts_with_message'),
                      onOpenModels: onOpenModels,
                    )
                  else if (!embRunning)
                    _OfflineHint(
                      title: L10n.t('engine_no_model'),
                      action: onOpenModels == null ? null : L10n.t('engine_start_model'),
                      onOpenModels: onOpenModels,
                    ),
                  if (localBesideOther) ...[
                    _divider(c.borderSoft),
                    _LiveIndicator(
                      icon: Icons.memory,
                      label: localIsIdle
                          ? L10n.t('model_loaded_not_answering',
                              {'name': chatModelName})
                          : chatModelName,
                      idleHint: localIsIdle
                          ? L10n.t('model_loaded_not_answering_tip')
                          : null,
                      onStop: () => _stopChatModel(ref),
                    ),
                  ],
                  if (embRunning) ...[
                    // The offline hint above only renders when !embRunning, so
                    // "chatRunning || isApiProvider" alone misses the case where it
                    // fired instead — same firstSlotHasContent check as below.
                    if (firstSlotHasContent) _divider(c.borderSoft),
                    _LiveIndicator(
                      icon: Icons.hub_outlined,
                      label: '${L10n.t('engine_memory')}: ${_fileName(emb!.modelPath)}',
                      stopHint: L10n.t('engine_memory_stop_tip'),
                      onStop: () async {
                        await ref.read(apiClientProvider).stopEmbeddingModel();
                        ref.invalidate(embeddingStatusProvider);
                      },
                    ),
                  ] else if (memoryEnabled) ...[
                    // Memory is turned on in Settings but no embedding server is
                    // actually running: Memo remembers all the same, but searches
                    // by keyword only until this is fixed.
                    //
                    // firstSlotHasContent (not "chatRunning || isApiProvider"): the
                    // offline hint renders whenever chat isn't running AND there's
                    // no active API provider AND embedding isn't running either —
                    // exactly the state a fully-offline install starts in. The old
                    // check missed that case, so the offline hint and this warning
                    // rendered stuck together with no gap between them.
                    if (firstSlotHasContent) _divider(c.borderSoft),
                    _MemoryWarningIndicator(hasModel: hasEmbeddingModel, onTap: onOpenModels),
                  ],
                  if (activeDownloads.isNotEmpty) ...[
                    if (firstSlotHasContent || secondSlotHasContent) _divider(c.borderSoft),
                    _DownloadIndicator(
                      downloads: activeDownloads,
                      onTap: onOpenModels,
                    ),
                  ],
                  // Auto-permission indicator
                  if (ref.watch(agentAutoPermissionProvider)) ...[
                    _divider(c.borderSoft),
                    Tooltip(
                      message: L10n.t('auto_permission_tooltip'),
                      child: InkWell(
                        key: const Key('auto_approve_strip'),
                        onTap: () => switchAutoApprove(context, ref, on: false),
                        child: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Icon(Icons.lock_open_rounded, size: 13, color: MemoTheme.warningOrange),
                            const SizedBox(width: 4),
                            Text(
                              L10n.t('auto_permission_short'),
                              style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: MemoTheme.warningOrange),
                            ),
                          ],
                        ),
                      ),
                    ),
                  ],
                  // Orchestra mode indicator
                  if (ref.watch(orchestraConfigProvider).valueOrNull?.enabled == true) ...[
                    _divider(c.borderSoft),
                    InkWell(
                      onTap: () => showDialog<void>(
                        context: context,
                        builder: (_) => const OrchestraConfigDialog(),
                      ),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Container(
                            width: 7, height: 7,
                            decoration: BoxDecoration(color: MemoTheme.accent, shape: BoxShape.circle),
                          ),
                          const SizedBox(width: 8),
                          SvgIcon('music-notes',
                              size: 13, color: MemoTheme.accent),
                          const SizedBox(width: 4),
                          Text(
                            L10n.t('orchestra_short'),
                            style: TextStyle(fontSize: 12, fontWeight: FontWeight.w500, color: c.textMain),
                          ),
                        ],
                      ),
                    ),
                  ],
                  if (ref.watch(moodEnabledProvider).valueOrNull == true) ...[
                    _divider(c.borderSoft),
                    const MoodGauge(),
                  ],
                  if (codeSubMode != null) ...[
                    _divider(c.borderSoft),
                    _CodeSubModeIndicator(chatId: activeChatId, subMode: codeSubMode),
                  ],
                ],
              ),
            ),
          ),
          const SizedBox(width: 8),
          // How full the model's context window is — tap for the breakdown and,
          // on a Subscriptions model, the account's usage limits.
          const ContextRing(),
          const SizedBox(width: 4),
          if (onOpenModels != null)
            MouseRegion(
              cursor: SystemMouseCursors.click,
              child: GestureDetector(
                onTap: onOpenModels,
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(
                      L10n.t('engine_open_models'),
                      style: TextStyle(
                          fontSize: 12,
                          fontWeight: FontWeight.w500,
                          color: c.textMuted),
                    ),
                    const SizedBox(width: 4),
                    Icon(Icons.chevron_right, size: 16, color: c.textMuted),
                  ],
                ),
              ),
            ),
        ],
      ),
    );
  }

  Widget _divider(Color color) => Container(
        width: 1,
        height: 18,
        margin: const EdgeInsets.symmetric(horizontal: 14),
        color: color,
      );
}

MouseCursor _cursorFor(VoidCallback? onTap) =>
    onTap == null ? MouseCursor.defer : SystemMouseCursors.click;

class _LiveIndicator extends StatelessWidget {
  final IconData icon;
  final String label;
  final Future<void> Function() onStop;

  /// Set when the model is loaded but not in use: explains why, and the dot is
  /// not green.
  final String? idleHint;

  /// What stopping does, when that is not plain from "Stop model".
  final String? stopHint;
  const _LiveIndicator({
    required this.icon,
    required this.label,
    required this.onStop,
    this.idleHint,
    this.stopHint,
  });

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Container(
          width: 7,
          height: 7,
          decoration: BoxDecoration(
              color: idleHint == null ? MemoTheme.green : c.textDim,
              shape: BoxShape.circle),
        ),
        const SizedBox(width: 8),
        Icon(icon, size: 15, color: c.textMuted),
        const SizedBox(width: 6),
        Tooltip(
          message: idleHint ?? label,
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 240),
            child: Text(
              label,
              style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w500,
                  color: idleHint == null ? c.textMain : c.textDim),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
          ),
        ),
        const SizedBox(width: 8),
        Tooltip(
          message: stopHint ?? L10n.t('stop_model'),
          child: MouseRegion(
            cursor: SystemMouseCursors.click,
            child: GestureDetector(
              onTap: onStop,
              child: Icon(Icons.stop_circle_outlined,
                  size: 16, color: c.textDim),
            ),
          ),
        ),
      ],
    );
  }
}

/// The local model is being loaded.
class _StartingIndicator extends StatelessWidget {
  final String name;
  const _StartingIndicator({required this.name});

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        SizedBox(
          width: 12,
          height: 12,
          child: CircularProgressIndicator(
            strokeWidth: 2,
            color: MemoTheme.accent,
          ),
        ),
        const SizedBox(width: 8),
        ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 280),
          child: Text(
            L10n.t('model_starting_status', {'name': name}),
            style: TextStyle(
                fontSize: 12, fontWeight: FontWeight.w500, color: c.textMain),
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
          ),
        ),
      ],
    );
  }
}

class _CLIModeIndicator extends StatelessWidget {
  final String cliType;
  const _CLIModeIndicator({required this.cliType});

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final displayName = ProviderDefaults.displayNames[cliType] ?? cliType;

    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Container(
          width: 7,
          height: 7,
          decoration: BoxDecoration(
              color: MemoTheme.accent, shape: BoxShape.circle),
        ),
        const SizedBox(width: 8),
        Icon(Icons.terminal_rounded, size: 16, color: MemoTheme.accent),
        const SizedBox(width: 6),
        Text(
          L10n.t('engine_cli_mode', {'name': displayName}),
          style: TextStyle(
              fontSize: 12,
              fontWeight: FontWeight.w500,
              color: c.textMain),
        ),
      ],
    );
  }
}

class _ApiProviderIndicator extends StatelessWidget {
  final String providerName;
  final List<ProviderConfig> providers;
  const _ApiProviderIndicator({
    required this.providerName,
    this.providers = const [],
  });

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    if (providerName == kAutoRouteProviderName) {
      return Tooltip(
        message: L10n.t('auto_route_help'),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Container(
              width: 7,
              height: 7,
              decoration: BoxDecoration(
                  color: MemoTheme.green, shape: BoxShape.circle),
            ),
            const SizedBox(width: 8),
            Icon(Icons.auto_awesome_outlined,
                size: 15, color: MemoTheme.accent),
            const SizedBox(width: 6),
            ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 220),
              child: Text(
                L10n.t('auto_route'),
                overflow: TextOverflow.ellipsis,
                maxLines: 1,
                style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w500,
                    color: c.textMain),
              ),
            ),
          ],
        ),
      );
    }

    ProviderConfig? match;
    for (final cfg in providers) {
      if (cfg.name == providerName || cfg.type == providerName) {
        match = cfg;
        break;
      }
    }
    final providerType = match?.type ?? providerName;
    final providerDisplay =
        ProviderDefaults.displayNames[providerType] ?? providerName;
    final rawModel = match?.model.trim() ?? '';
    final String modelLabel;
    if (rawModel.isEmpty) {
      modelLabel = providerDisplay;
    } else if (providerName == kSubscriptionsProviderName) {
      modelLabel = prettyModelName(rawModel).label;
    } else if (rawModel.contains('/') || rawModel.contains('\\')) {
      final base = p.basename(rawModel);
      modelLabel = base.isNotEmpty ? base : rawModel;
    } else {
      modelLabel = rawModel;
    }

    final isSubsModel =
        providerName == kSubscriptionsProviderName && rawModel.isNotEmpty;
    final tooltipText = rawModel.isNotEmpty && modelLabel != providerDisplay
        ? '$providerDisplay · $rawModel'
        : providerDisplay;

    return Tooltip(
      message: tooltipText,
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Container(
            width: 7,
            height: 7,
            decoration: BoxDecoration(
                color: MemoTheme.green, shape: BoxShape.circle),
          ),
          const SizedBox(width: 8),
          isSubsModel
              ? modelFamilyLogo(rawModel, size: 16)
              : providerLogoWidget(providerType, size: 16),
          const SizedBox(width: 6),
          ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 220),
            child: Text(
              modelLabel,
              overflow: TextOverflow.ellipsis,
              maxLines: 1,
              style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w500,
                  color: c.textMain),
            ),
          ),
        ],
      ),
    );
  }
}

/// Nothing runs: what is the case ([title]) and what comes next ([action]).
class _OfflineHint extends StatelessWidget {
  final String title;
  final String? action;
  final VoidCallback? onOpenModels;
  const _OfflineHint({
    required this.title,
    required this.action,
    required this.onOpenModels,
  });

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return MouseRegion(
      cursor: _cursorFor(onOpenModels),
      child: GestureDetector(
        onTap: onOpenModels,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Container(
              width: 7,
              height: 7,
              decoration: BoxDecoration(
                  color: c.textDim, shape: BoxShape.circle),
            ),
            const SizedBox(width: 8),
            ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 240),
              child: Text(
                title,
                style: TextStyle(fontSize: 12, color: c.textDim),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
            ),
            if (action != null) ...[
              const SizedBox(width: 10),
              Text(
                '· $action',
                style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w500,
                    color: MemoTheme.accent),
              ),
            ],
          ],
        ),
      ),
    );
  }
}

/// Code Mode's plan/auto/build sub-mode for the currently active chat —
/// only rendered by the caller when Code Mode is actually on for that chat.
/// Ctrl+Tab cycles it (chat_input.dart's _handleHardwareKeyEvent); tapping
/// this chip does the same (agent_provider.dart's cycleChatCodeSubMode, so
/// the two triggers can't drift apart).
class _CodeSubModeIndicator extends ConsumerWidget {
  final String chatId;
  final String subMode;
  const _CodeSubModeIndicator({required this.chatId, required this.subMode});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final Color color;
    final IconData icon;
    final String label;
    final String tip;
    switch (subMode) {
      case 'plan':
        tip = L10n.t('code_submode_plan_tip');
        color = MemoTheme.accent;
        icon = Icons.checklist_outlined;
        label = L10n.t('code_submode_plan');
      case 'build':
        tip = L10n.t('code_submode_build_tip');
        color = MemoTheme.warningOrange;
        icon = Icons.bolt;
        label = L10n.t('code_submode_build');
      default:
        tip = L10n.t('code_submode_auto_tip');
        color = MemoTheme.green;
        icon = Icons.code;
        label = L10n.t('code_submode_auto');
    }

    return Tooltip(
      message: '$tip\n${L10n.t('code_submode_tab_hint')}',
      child: MouseRegion(
        cursor: SystemMouseCursors.click,
        child: GestureDetector(
          onTap: () => cycleChatCodeSubMode(ref, chatId),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Container(
                width: 7,
                height: 7,
                decoration: BoxDecoration(color: color, shape: BoxShape.circle),
              ),
              const SizedBox(width: 6),
              Icon(icon, size: 13, color: color),
              const SizedBox(width: 4),
              Text(label, style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: color)),
            ],
          ),
        ),
      ),
    );
  }
}

/// Memory is enabled in Settings but the embedding server isn't running. Memo
/// goes on remembering and finds it by keyword only, which nobody would notice.
/// Says so here, with a call to action tailored to the actual cause: no
/// embedding model downloaded yet vs. one exists but isn't running.
class _MemoryWarningIndicator extends StatelessWidget {
  final bool hasModel;
  final VoidCallback? onTap;
  const _MemoryWarningIndicator({required this.hasModel, required this.onTap});

  @override
  Widget build(BuildContext context) {
    // A system leaves the model out on purpose: that is no fault to warn about.
    final asDelivered = partOfSystem && !hasModel;
    final color = asDelivered ? MemoTheme.of(context).textMuted : MemoTheme.warningOrange;
    return MouseRegion(
      cursor: _cursorFor(onTap),
      child: GestureDetector(
        onTap: onTap,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Container(
              width: 7,
              height: 7,
              decoration: BoxDecoration(color: color, shape: BoxShape.circle),
            ),
            const SizedBox(width: 8),
            Text(
              hasModel || asDelivered
                  ? L10n.t('engine_memory_stopped')
                  : L10n.t('engine_memory_missing'),
              style: TextStyle(fontSize: 12, color: color),
            ),
            if (onTap != null) ...[
              const SizedBox(width: 10),
              Text(
                '· ${hasModel ? L10n.t('engine_memory_stopped_action') : L10n.t('engine_memory_missing_action')}',
                style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w500,
                    color: MemoTheme.accent),
              ),
            ],
          ],
        ),
      ),
    );
  }
}

/// Ambient download status, always visible regardless of screen (this strip
/// lives at the app-shell level). One download shows its filename; several
/// at once collapse into a single "downloading models" label so the strip
/// stays compact — with the percentage as the average of all of them.
class _DownloadIndicator extends StatelessWidget {
  final List<DownloadProgress> downloads;
  final VoidCallback? onTap;
  const _DownloadIndicator({required this.downloads, required this.onTap});

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final isMulti = downloads.length > 1;
    final avgPercent =
        downloads.map((d) => d.percent).reduce((a, b) => a + b) / downloads.length;
    final label = isMulti
        ? L10n.t('engine_downloading_models')
        : p.basename(downloads.first.filename);

    return MouseRegion(
      cursor: _cursorFor(onTap),
      child: GestureDetector(
        onTap: onTap,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            SizedBox(
              width: 14,
              height: 14,
              child: CircularProgressIndicator(
                strokeWidth: 2,
                value: avgPercent > 0 ? avgPercent / 100 : null,
                color: MemoTheme.accent,
              ),
            ),
            const SizedBox(width: 8),
            Icon(Icons.download_rounded, size: 14, color: c.textMuted),
            const SizedBox(width: 6),
            ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 160),
              child: Text(
                label,
                style: TextStyle(
                    fontSize: 12, fontWeight: FontWeight.w500, color: c.textMain),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
            ),
            const SizedBox(width: 6),
            Text(
              '${avgPercent.toStringAsFixed(0)}%',
              style: TextStyle(
                  fontSize: 12, fontWeight: FontWeight.w600, color: MemoTheme.accent),
            ),
          ],
        ),
      ),
    );
  }
}
