import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import '../../../core/theme.dart';
import '../../../core/l10n.dart';
import '../../../core/backend_url.dart';
import '../../../core/platform_capabilities.dart';
import '../../../providers/agent_provider.dart';
import '../../../providers/chat_provider.dart';
import '../../../providers/mascot_provider.dart';
import '../../memo_mascot.dart';
import '../../../providers/models_provider.dart';
import '../../../models/browser_install_progress.dart';
import '../../../providers/settings_provider.dart';
import '../../../core/friendly_error.dart';
import '../../error_retry.dart';
import '../section_tab_bar.dart';
import '../settings_search.dart';
import '../../../core/app_restart.dart';

class _GeneralSection {
  final GeneralSection id;
  final IconData icon;
  final String label;
  final WidgetBuilder builder;
  const _GeneralSection({
    required this.id,
    required this.icon,
    required this.label,
    required this.builder,
  });
}

class GeneralTab extends ConsumerStatefulWidget {
  const GeneralTab({super.key, this.initialSection});

  /// The section to open on, for a hit of the settings search.
  final GeneralSection? initialSection;

  @override
  ConsumerState<GeneralTab> createState() => _GeneralTabState();
}

class _GeneralTabState extends ConsumerState<GeneralTab> {
  late GeneralSection _activeSection =
      widget.initialSection ?? GeneralSection.basics;

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);

    // Sections instead of one long stacked ListView — General used to run
    // language/theme/streaming, tray/mascot, memory/browser/whisper/minimal
    // mode, three reset rows and the whole CLI/uninstall flow one after
    // another, so reaching the uninstall section meant scrolling past
    // everything else. A list (not a fixed switch) so the tray/mascot
    // section — desktop-only, see generalSectionAvailable — simply
    // isn't in the list on web/mobile builds rather than existing as an
    // empty pane; both the pill bar and the content pane read from the
    // same list, so their indices can never drift apart.
    final sections = <_GeneralSection>[
      _GeneralSection(
        id: GeneralSection.basics,
        icon: Icons.tune,
        label: L10n.t('general_tab_basics'),
        builder: _buildBasicsSection,
      ),
      if (generalSectionAvailable(GeneralSection.desktop))
        _GeneralSection(
          id: GeneralSection.desktop,
          icon: Icons.face_outlined,
          label: L10n.t('general_tab_appearance'),
          builder: _buildAppearanceSection,
        ),
      _GeneralSection(
        id: GeneralSection.features,
        icon: Icons.extension_outlined,
        label: L10n.t('general_tab_features'),
        builder: _buildFeaturesSection,
      ),
      _GeneralSection(
        id: GeneralSection.reset,
        icon: Icons.restart_alt,
        label: L10n.t('general_tab_reset'),
        builder: _buildResetSection,
      ),
      if (generalSectionAvailable(GeneralSection.cli))
        _GeneralSection(
          id: GeneralSection.cli,
          icon: Icons.terminal,
          label: L10n.t('general_tab_cli'),
          builder: (context) => const _CliUninstallSection(),
        ),
    ];
    final found = sections.indexWhere((s) => s.id == _activeSection);
    final activeIndex = found < 0 ? 0 : found;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(32, 28, 32, 0),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                L10n.t('general'),
                style: Theme.of(context).textTheme.titleLarge?.copyWith(
                  fontWeight: FontWeight.bold,
                  color: theme.textMain,
                ),
              ),
              const SizedBox(height: 18),
              SectionTabBar(
                selected: activeIndex,
                onSelected: (i) => setState(() => _activeSection = sections[i].id),
                items: [
                  for (final s in sections) SectionTabItem(s.icon, s.label),
                ],
              ),
            ],
          ),
        ),
        const SizedBox(height: 14),
        Divider(height: 1, color: theme.borderSoft),
        Expanded(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(32, 20, 32, 32),
            children: [sections[activeIndex].builder(context)],
          ),
        ),
      ],
    );
  }

  Widget _buildBasicsSection(BuildContext context) {
    final locale = ref.watch(localeProvider);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        // Language Selection
        Text(
          L10n.t('language'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        Container(
          padding: EdgeInsets.symmetric(horizontal: 16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: DropdownButtonHideUnderline(
            child: DropdownButton<MemoLocale>(
              value: locale,
              isExpanded: true,
              dropdownColor: MemoTheme.of(context).bgPanel.withValues(alpha: 1.0),
              elevation: 8,
              icon: Icon(
                Icons.arrow_drop_down,
                color: MemoTheme.of(context).textDim,
              ),
              items: [
                DropdownMenuItem(value: MemoLocale.tr, child: Text(L10n.t('lang_turkish'))),
                DropdownMenuItem(value: MemoLocale.en, child: Text(L10n.t('lang_english'))),
              ],
              onChanged: (val) {
                if (val != null) {
                  ref.read(localeProvider.notifier).setLocale(val);
                }
              },
            ),
          ),
        ),

        SizedBox(height: 32),

        // Streaming Toggle
        Text(
          L10n.t('streaming'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        Container(
          padding: EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: Row(
            mainAxisAlignment: MainAxisAlignment.spaceBetween,
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      ref.watch(streamingEnabledProvider) ? L10n.t('on') : L10n.t('off'),
                      style: TextStyle(
                        fontSize: 14,
                        color: MemoTheme.of(context).textMain,
                      ),
                    ),
                    SizedBox(height: 4),
                    Text(
                      L10n.t('streaming_off_desc'),
                      style: TextStyle(
                        fontSize: 12,
                        color: MemoTheme.of(context).textDim,
                      ),
                    ),
                  ],
                ),
              ),
              Switch(
                value: ref.watch(streamingEnabledProvider),
                activeThumbColor: MemoTheme.accent,
                inactiveThumbColor: MemoTheme.of(context).textDim,
                inactiveTrackColor: MemoTheme.of(context).bgHover,
                trackOutlineColor: WidgetStateProperty.all(MemoTheme.of(context).borderHover),
                onChanged: (_) {
                  ref.read(streamingEnabledProvider.notifier).toggle();
                },
              ),
            ],
          ),
        ),
      ],
    );
  }

  Widget _buildAppearanceSection(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        // Minimize to Tray Toggle — desktop only (window_manager/tray_manager
        // have no web/mobile implementation, see core/tray_controller.dart).
        Text(
          L10n.t('minimize_to_tray_title'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        Container(
          padding: EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: Row(
            mainAxisAlignment: MainAxisAlignment.spaceBetween,
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      ref.watch(minimizeToTrayProvider) ? L10n.t('on') : L10n.t('off'),
                      style: TextStyle(
                        fontSize: 14,
                        color: MemoTheme.of(context).textMain,
                      ),
                    ),
                    SizedBox(height: 4),
                    Text(
                      L10n.t('minimize_to_tray_desc'),
                      style: TextStyle(
                        fontSize: 12,
                        color: MemoTheme.of(context).textDim,
                      ),
                    ),
                  ],
                ),
              ),
              Switch(
                value: ref.watch(minimizeToTrayProvider),
                activeThumbColor: MemoTheme.accent,
                inactiveThumbColor: MemoTheme.of(context).textDim,
                inactiveTrackColor: MemoTheme.of(context).bgHover,
                trackOutlineColor: WidgetStateProperty.all(MemoTheme.of(context).borderHover),
                onChanged: (v) {
                  ref.read(minimizeToTrayProvider.notifier).setEnabled(v);
                },
              ),
            ],
          ),
        ),
        SizedBox(height: 32),

        // Desktop Mascot Toggle — same platforms as minimize-to-tray
        // above, and the same desktop_multi_window window either way (see
        // providers/mascot_provider.dart) whether opened from here or the
        // tray menu.
        Text(
          L10n.t('mascot_toggle_title'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        Container(
          padding: EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: Row(
            mainAxisAlignment: MainAxisAlignment.spaceBetween,
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      ref.watch(mascotWindowOpenProvider) ? L10n.t('on') : L10n.t('off'),
                      style: TextStyle(
                        fontSize: 14,
                        color: MemoTheme.of(context).textMain,
                      ),
                    ),
                    SizedBox(height: 4),
                    Text(
                      L10n.t('mascot_toggle_desc'),
                      style: TextStyle(
                        fontSize: 12,
                        color: MemoTheme.of(context).textDim,
                      ),
                    ),
                  ],
                ),
              ),
              Switch(
                value: ref.watch(mascotWindowOpenProvider),
                activeThumbColor: MemoTheme.accent,
                inactiveThumbColor: MemoTheme.of(context).textDim,
                inactiveTrackColor: MemoTheme.of(context).bgHover,
                trackOutlineColor: WidgetStateProperty.all(MemoTheme.of(context).borderHover),
                onChanged: (_) {
                  ref.read(mascotWindowProvider.notifier).toggle();
                },
              ),
            ],
          ),
        ),
        SizedBox(height: 16),

        // Mascot Character — a second, user-picked skin (see
        // widgets/memo_mascot.dart's MascotSkin) on top of the same
        // mood/gesture rig, not a separate feature. Live previews (real
        // MemoMascot instances, not screenshots) so the choice is
        // actually informed.
        Text(
          L10n.t('mascot_skin_title'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 4),
        Text(
          L10n.t('mascot_skin_desc'),
          style: TextStyle(fontSize: 12, color: MemoTheme.of(context).textDim),
        ),
        SizedBox(height: 12),
        Row(
          children: [
            Expanded(
              child: _MascotSkinOption(
                skin: MascotSkin.classic,
                label: L10n.t('mascot_skin_classic'),
                selected: ref.watch(mascotSkinProvider) != 'pixel',
                onTap: () => ref.read(mascotSkinProvider.notifier).setSkin('classic'),
              ),
            ),
            SizedBox(width: 12),
            Expanded(
              child: _MascotSkinOption(
                skin: MascotSkin.pixel,
                label: L10n.t('mascot_skin_pixel'),
                selected: ref.watch(mascotSkinProvider) == 'pixel',
                onTap: () => ref.read(mascotSkinProvider.notifier).setSkin('pixel'),
              ),
            ),
          ],
        ),
      ],
    );
  }

  Widget _buildFeaturesSection(BuildContext context) {
    final memoryEnabledAsync = ref.watch(memoryEnabledProvider);
    final embeddingStatus = ref.watch(embeddingStatusProvider);
    final whisperEnabledAsync = ref.watch(whisperEnabledProvider);
    final minimalModeAsync = ref.watch(minimalModeProvider);

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        // Memory Toggle
        Text(
          L10n.t('memory_section'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        Container(
          padding: EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: memoryEnabledAsync.when(
            loading: () => SizedBox(
              height: 24,
              child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
            ),
            error: (e, _) => ErrorRetryLine(
              error: e,
              onRetry: () => ref.invalidate(memoryEnabledProvider),
            ),
            data: (enabled) => Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  mainAxisAlignment: MainAxisAlignment.spaceBetween,
                  children: [
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            enabled ? L10n.t('memory_active') : L10n.t('memory_disabled'),
                            style: TextStyle(
                              fontSize: 14,
                              color: MemoTheme.of(context).textMain,
                            ),
                          ),
                          SizedBox(height: 4),
                          Text(
                            L10n.t('memory_toggle_desc'),
                            style: TextStyle(
                              fontSize: 12,
                              color: MemoTheme.of(context).textDim,
                            ),
                          ),
                        ],
                      ),
                    ),
                    Switch(
                      value: enabled,
                      activeThumbColor: MemoTheme.accent,
                      inactiveThumbColor: MemoTheme.of(context).textDim,
                      inactiveTrackColor: MemoTheme.of(context).bgHover,
                      trackOutlineColor: WidgetStateProperty.all(MemoTheme.of(context).borderHover),
                      onChanged: (_) async {
                        try {
                          await ref.read(memoryEnabledProvider.notifier).toggle();
                        } catch (e) {
                          if (context.mounted) {
                            ScaffoldMessenger.of(context).showSnackBar(
                              SnackBar(content: Text('${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}')),
                            );
                          }
                        }
                      },
                    ),
                  ],
                ),
                if (enabled) ...[
                  SizedBox(height: 10),
                  _EmbeddingStatusRow(embeddingStatus),
                ],
              ],
            ),
          ),
        ),

        SizedBox(height: 32),

        // Browser Engine
        Text(
          L10n.t('browser_engine_section'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        const _BrowserEngineSection(),

        SizedBox(height: 32),

        // Whisper (STT) Toggle
        Text(
          L10n.t('whisper_section'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        Container(
          padding: EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: whisperEnabledAsync.when(
            loading: () => SizedBox(
              height: 24,
              child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
            ),
            error: (e, _) => ErrorRetryLine(
              error: e,
              onRetry: () => ref.invalidate(whisperEnabledProvider),
            ),
            data: (enabled) => Row(
              mainAxisAlignment: MainAxisAlignment.spaceBetween,
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        enabled ? L10n.t('whisper_active') : L10n.t('whisper_disabled'),
                        style: TextStyle(
                          fontSize: 14,
                          color: MemoTheme.of(context).textMain,
                        ),
                      ),
                      SizedBox(height: 4),
                      Text(
                        L10n.t('whisper_toggle_desc'),
                        style: TextStyle(
                          fontSize: 12,
                          color: MemoTheme.of(context).textDim,
                        ),
                      ),
                    ],
                  ),
                ),
                Switch(
                  value: enabled,
                  activeThumbColor: MemoTheme.accent,
                  inactiveThumbColor: MemoTheme.of(context).textDim,
                  inactiveTrackColor: MemoTheme.of(context).bgHover,
                  trackOutlineColor: WidgetStateProperty.all(MemoTheme.of(context).borderHover),
                  onChanged: (_) async {
                    try {
                      await ref.read(whisperEnabledProvider.notifier).toggle();
                    } catch (e) {
                      if (context.mounted) {
                        ScaffoldMessenger.of(context).showSnackBar(
                          SnackBar(content: Text('${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}')),
                        );
                      }
                    }
                  },
                ),
              ],
            ),
          ),
        ),

        SizedBox(height: 32),

        // Minimal Mode Toggle
        Text(
          L10n.t('minimal_mode_section'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        Container(
          padding: EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: minimalModeAsync.when(
            loading: () => SizedBox(
              height: 24,
              child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
            ),
            error: (e, _) => ErrorRetryLine(
              error: e,
              onRetry: () => ref.invalidate(minimalModeProvider),
            ),
            data: (enabled) => Row(
              mainAxisAlignment: MainAxisAlignment.spaceBetween,
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        enabled
                            ? L10n.t('minimal_mode_active')
                            : L10n.t('minimal_mode_disabled'),
                        style: TextStyle(
                          fontSize: 14,
                          color: MemoTheme.of(context).textMain,
                        ),
                      ),
                      SizedBox(height: 4),
                      Text(
                        L10n.t('minimal_mode_toggle_desc'),
                        style: TextStyle(
                          fontSize: 12,
                          color: MemoTheme.of(context).textDim,
                        ),
                      ),
                    ],
                  ),
                ),
                Switch(
                  value: enabled,
                  activeThumbColor: MemoTheme.accent,
                  inactiveThumbColor: MemoTheme.of(context).textDim,
                  inactiveTrackColor: MemoTheme.of(context).bgHover,
                  trackOutlineColor: WidgetStateProperty.all(MemoTheme.of(context).borderHover),
                  onChanged: (_) async {
                    try {
                      await ref.read(minimalModeProvider.notifier).toggle();
                    } catch (e) {
                      if (context.mounted) {
                        ScaffoldMessenger.of(context).showSnackBar(
                          SnackBar(content: Text('${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}')),
                        );
                      }
                    }
                  },
                ),
              ],
            ),
          ),
        ),
        if (minimalModeAsync.valueOrNull == true) ...[
          SizedBox(height: 8),
          const _MinimalModeOverridesDropdown(),
        ],

        SizedBox(height: 32),

        // Agent Mode Toggle
        _buildFeatureToggleCard(
          context,
          sectionTitle: L10n.t('agent_mode_section'),
          statusTitle: ref.watch(agentEnabledProvider)
              ? L10n.t('agent_mode_active')
              : L10n.t('agent_mode_off_label'),
          description: L10n.t('agent_mode_tooltip'),
          value: ref.watch(agentEnabledProvider),
          onChanged: (val) =>
              ref.read(agentEnabledProvider.notifier).setEnabled(val),
        ),

        SizedBox(height: 16),

        // On-Demand Tool Loading Toggle
        _buildFeatureToggleCard(
          context,
          sectionTitle: L10n.t('on_demand_tools_section'),
          statusTitle: ref.watch(onDemandToolsProvider)
              ? L10n.t('on_demand_tools_on')
              : L10n.t('on_demand_tools_off'),
          description: L10n.t('on_demand_tools_desc'),
          value: ref.watch(onDemandToolsProvider),
          onChanged: (val) =>
              ref.read(onDemandToolsProvider.notifier).setEnabled(val),
        ),

        const _AgentTurnLimitCard(),

        SizedBox(height: 32),

        // Web Search Toggle
        _buildFeatureToggleCard(
          context,
          sectionTitle: L10n.t('web_search_section'),
          statusTitle: ref.watch(webSearchModeProvider)
              ? L10n.t('web_search_on')
              : L10n.t('web_search_off'),
          description: L10n.t('web_search_toggle_desc'),
          value: ref.watch(webSearchModeProvider),
          onChanged: (val) =>
              ref.read(webSearchModeProvider.notifier).setEnabled(val),
        ),
      ],
    );
  }

  Widget _buildFeatureToggleCard(
    BuildContext context, {
    required String sectionTitle,
    required String statusTitle,
    required String description,
    required bool value,
    required ValueChanged<bool> onChanged,
  }) {
    final theme = MemoTheme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(
          sectionTitle,
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w600,
            color: theme.textMain,
          ),
        ),
        const SizedBox(height: 12),
        Container(
          padding: const EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: theme.bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: theme.borderSoft),
          ),
          child: Row(
            mainAxisAlignment: MainAxisAlignment.spaceBetween,
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      statusTitle,
                      style: TextStyle(fontSize: 14, color: theme.textMain),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      description,
                      style: TextStyle(fontSize: 12, color: theme.textDim),
                    ),
                  ],
                ),
              ),
              Switch(
                value: value,
                activeThumbColor: MemoTheme.accent,
                inactiveThumbColor: theme.textDim,
                inactiveTrackColor: theme.bgHover,
                trackOutlineColor: WidgetStateProperty.all(theme.borderHover),
                onChanged: onChanged,
              ),
            ],
          ),
        ),
      ],
    );
  }

  Widget _buildResetSection(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Container(
          padding: EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  L10n.t('settings_reset_setup'),
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 14,
                    color: MemoTheme.of(context).textMain,
                  ),
                ),
              ),
              const SizedBox(width: 8),
              OutlinedButton(
                onPressed: () {
                  ref.read(setupCompleteProvider.notifier).resetSetup();
                  Navigator.of(context).pop();
                },
                child: Text(L10n.t('reset')),
              ),
            ],
          ),
        ),
        const SizedBox(height: 12),
        Container(
          padding: const EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  L10n.t('settings_reset_tour'),
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 14,
                    color: MemoTheme.of(context).textMain,
                  ),
                ),
              ),
              const SizedBox(width: 8),
              OutlinedButton(
                onPressed: () {
                  ref.read(tourSeenProvider.notifier).resetTour();
                  Navigator.of(context).pop();
                },
                child: Text(L10n.t('reset')),
              ),
            ],
          ),
        ),
        const SizedBox(height: 12),
        Container(
          padding: const EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: MemoTheme.of(context).borderSoft),
          ),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  L10n.t('settings_reset_launchpad'),
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 14,
                    color: MemoTheme.of(context).textMain,
                  ),
                ),
              ),
              const SizedBox(width: 8),
              OutlinedButton(
                onPressed: () {
                  ref.read(launchpadSeenProvider.notifier).reset();
                  Navigator.of(context).pop();
                },
                child: Text(L10n.t('reset')),
              ),
            ],
          ),
        ),
      ],
    );
  }
}

/// Collapsible "keep these on anyway" breakdown, shown only while Minimal
/// Mode itself is on — each checkbox re-enables one category without
/// requiring Minimal Mode to be turned off entirely (see
/// minimalModeOverridesProvider's doc comment).
class _MinimalModeOverridesDropdown extends ConsumerWidget {
  const _MinimalModeOverridesDropdown();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = MemoTheme.of(context);
    final overridesAsync = ref.watch(minimalModeOverridesProvider);

    return Container(
      decoration: BoxDecoration(
        color: theme.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: theme.borderSoft),
      ),
      child: overridesAsync.when(
        loading: () => Padding(
          padding: EdgeInsets.all(16),
          child: SizedBox(
            height: 20,
            child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
          ),
        ),
        error: (e, _) => Padding(
          padding: EdgeInsets.all(16),
          child: ErrorRetryLine(
            error: e,
            onRetry: () => ref.invalidate(minimalModeOverridesProvider),
          ),
        ),
        data: (overrides) => Theme(
          // ExpansionTile's default divider clashes with this panel's own
          // border — flatten it so the collapsed/expanded states look like
          // one continuous card, matching the Minimal Mode container above.
          data: Theme.of(context).copyWith(dividerColor: Colors.transparent),
          child: ExpansionTile(
            tilePadding: EdgeInsets.symmetric(horizontal: 16),
            childrenPadding: EdgeInsets.only(left: 16, right: 16, bottom: 12),
            title: Text(
              L10n.t('minimal_mode_overrides_title'),
              style: TextStyle(fontSize: 13, color: theme.textMain),
            ),
            subtitle: Text(
              L10n.t('minimal_mode_overrides_desc'),
              style: TextStyle(fontSize: 11, color: theme.textDim),
            ),
            children: [
              _OverrideRow(
                title: L10n.t('minimal_mode_keep_persona'),
                desc: L10n.t('minimal_mode_keep_persona_desc'),
                value: overrides.keepPersona,
                onChanged: (v) => ref
                    .read(minimalModeOverridesProvider.notifier)
                    .save(overrides.copyWith(keepPersona: v)),
              ),
              _OverrideRow(
                title: L10n.t('minimal_mode_keep_capabilities'),
                desc: L10n.t('minimal_mode_keep_capabilities_desc'),
                value: overrides.keepCapabilities,
                onChanged: (v) => ref
                    .read(minimalModeOverridesProvider.notifier)
                    .save(overrides.copyWith(keepCapabilities: v)),
              ),
              _OverrideRow(
                title: L10n.t('minimal_mode_keep_passive'),
                desc: L10n.t('minimal_mode_keep_passive_desc'),
                value: overrides.keepPassive,
                onChanged: (v) => ref
                    .read(minimalModeOverridesProvider.notifier)
                    .save(overrides.copyWith(keepPassive: v)),
              ),
              _OverrideRow(
                title: L10n.t('minimal_mode_keep_proactive'),
                desc: L10n.t('minimal_mode_keep_proactive_desc'),
                value: overrides.keepProactive,
                onChanged: (v) => ref
                    .read(minimalModeOverridesProvider.notifier)
                    .save(overrides.copyWith(keepProactive: v)),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _OverrideRow extends StatelessWidget {
  final String title;
  final String desc;
  final bool value;
  final ValueChanged<bool> onChanged;

  const _OverrideRow({
    required this.title,
    required this.desc,
    required this.value,
    required this.onChanged,
  });

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Padding(
      padding: EdgeInsets.symmetric(vertical: 4),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(title, style: TextStyle(fontSize: 12.5, color: theme.textMain)),
                SizedBox(height: 2),
                Text(desc, style: TextStyle(fontSize: 11, color: theme.textDim)),
              ],
            ),
          ),
          SizedBox(
            height: 32,
            child: Switch(
              value: value,
              activeThumbColor: MemoTheme.accent,
              inactiveThumbColor: theme.textDim,
              inactiveTrackColor: theme.bgHover,
              trackOutlineColor: WidgetStateProperty.all(theme.borderHover),
              onChanged: (v) => onChanged(v),
            ),
          ),
        ],
      ),
    );
  }
}

class _EmbeddingStatusRow extends StatelessWidget {
  final AsyncValue<dynamic> status;
  const _EmbeddingStatusRow(this.status);

  static const _green = Color(0xFF6FA07B);

  @override
  Widget build(BuildContext context) {
    final running = status.valueOrNull?.running as bool? ?? false;
    final modelName = status.valueOrNull?.modelName as String? ?? '';
    final theme = MemoTheme.of(context);

    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
      decoration: BoxDecoration(
        color: running
            ? _green.withValues(alpha: 0.08)
            : theme.bgPanel,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(
          color: running
              ? _green.withValues(alpha: 0.35)
              : theme.borderSoft,
        ),
      ),
      child: Row(
        children: [
          if (running) ...[
            Icon(Icons.memory_rounded, size: 14, color: _green),
            const SizedBox(width: 7),
            Expanded(
              child: Text(
                modelName.isNotEmpty ? L10n.t('embedding_active_named', {'model': modelName}) : L10n.t('embedding_active_generic'),
                style: TextStyle(fontSize: 12, color: _green),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
            ),
          ] else ...[
            Icon(Icons.hub_outlined, size: 14, color: theme.textDim),
            const SizedBox(width: 7),
            Expanded(
              child: Text(
                L10n.t('embedding_off'),
                style: TextStyle(fontSize: 12, color: theme.textDim),
              ),
            ),
          ],
        ],
      ),
    );
  }
}

class _BrowserEngineSection extends ConsumerStatefulWidget {
  const _BrowserEngineSection();

  @override
  ConsumerState<_BrowserEngineSection> createState() => _BrowserEngineSectionState();
}

class _BrowserEngineSectionState extends ConsumerState<_BrowserEngineSection> {
  String _installError = '';

  Future<void> _install() async {
    setState(() => _installError = '');
    try {
      // Fire-and-forget: the backend starts the download in its own
      // goroutine, detached from this request, and returns right away —
      // browserInstallProgressProvider's polling picks up from here. This
      // means closing Settings (or the whole dialog) no longer aborts an
      // in-flight download the way the old blocking call did.
      await ref.read(apiClientProvider).installBrowserEngine();
    } catch (e) {
      if (!mounted) return;
      setState(() => _installError = L10n.t('browser_install_failed', {'e': FriendlyError.describeGeneric(e)}));
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final installedAsync = ref.watch(browserInstalledProvider);
    final keepAliveAsync = ref.watch(browserKeepAliveProvider);
    final installed = installedAsync.valueOrNull ?? false;
    final progress = ref.watch(browserInstallProgressProvider).valueOrNull ?? const BrowserInstallProgress();
    final installing = progress.active;

    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: theme.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: theme.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Icon(
                installed ? Icons.check_circle_outline : Icons.info_outline,
                size: 16,
                color: installed ? MemoTheme.accent : theme.textDim,
              ),
              const SizedBox(width: 8),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      installedAsync.isLoading
                          ? '…'
                          : (installed
                                ? L10n.t('browser_engine_installed')
                                : L10n.t('browser_engine_not_installed')),
                      style: TextStyle(fontSize: 14, color: theme.textMain),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      L10n.t('browser_engine_desc'),
                      style: TextStyle(fontSize: 12, color: theme.textDim),
                    ),
                  ],
                ),
              ),
              if (!installedAsync.isLoading && !installed && !installing) ...[
                const SizedBox(width: 12),
                SizedBox(
                  height: 32,
                  child: ElevatedButton(
                    onPressed: _install,
                    style: ElevatedButton.styleFrom(
                      backgroundColor: MemoTheme.accent,
                      foregroundColor: theme.textInverse,
                      padding: const EdgeInsets.symmetric(horizontal: 14),
                      shape: RoundedRectangleBorder(
                        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
                      ),
                    ),
                    child: Text(L10n.t('browser_install_button'), style: const TextStyle(fontSize: 12)),
                  ),
                ),
              ],
            ],
          ),
          if (installing) ...[
            const SizedBox(height: 10),
            Row(
              children: [
                Expanded(
                  child: ClipRRect(
                    borderRadius: BorderRadius.circular(4),
                    child: LinearProgressIndicator(
                      value: progress.totalBytes > 0 ? progress.percent / 100.0 : null,
                      minHeight: 4,
                      backgroundColor: theme.bgHover,
                      valueColor: AlwaysStoppedAnimation(MemoTheme.accent),
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                Text(
                  progress.totalBytes > 0
                      ? '${progress.percent.toStringAsFixed(0)}%${progress.speed.isNotEmpty ? ' · ${progress.speed}' : ''}'
                      : L10n.t('browser_installing'),
                  style: TextStyle(fontSize: 11, color: theme.textDim),
                ),
              ],
            ),
          ],
          if (_installError.isNotEmpty || progress.error != null && progress.error!.isNotEmpty) ...[
            const SizedBox(height: 8),
            Text(
              _installError.isNotEmpty
                  ? _installError
                  : L10n.t('browser_install_failed', {'e': progress.error!}),
              style: TextStyle(fontSize: 12, color: MemoTheme.red),
            ),
          ],
          const SizedBox(height: 14),
          Divider(height: 1, color: theme.borderSoft),
          const SizedBox(height: 14),
          Row(
            mainAxisAlignment: MainAxisAlignment.spaceBetween,
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(L10n.t('browser_keep_alive'), style: TextStyle(fontSize: 14, color: theme.textMain)),
                    const SizedBox(height: 4),
                    Text(L10n.t('browser_keep_alive_desc'), style: TextStyle(fontSize: 12, color: theme.textDim)),
                  ],
                ),
              ),
              Switch(
                value: keepAliveAsync.valueOrNull ?? false,
                activeThumbColor: MemoTheme.accent,
                inactiveThumbColor: theme.textDim,
                inactiveTrackColor: theme.bgHover,
                trackOutlineColor: WidgetStateProperty.all(theme.borderHover),
                onChanged: keepAliveAsync.isLoading
                    ? null
                    : (_) async {
                        try {
                          await ref.read(browserKeepAliveProvider.notifier).toggle();
                        } catch (e) {
                          if (context.mounted) {
                            ScaffoldMessenger.of(context).showSnackBar(
                              SnackBar(content: Text('${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}')),
                            );
                          }
                        }
                      },
              ),
            ],
          ),
        ],
      ),
    );
  }
}

/// CLI management (reinstall/remove the `memo` terminal command) and a full
/// uninstall, with an optional "keep memory" toggle. Windows has no separate
/// CLI wrapper to manage — memo.exe in {app} is the app itself — so those
/// two actions are hidden there and only the full-uninstall flow shows.
class _CliUninstallSection extends ConsumerStatefulWidget {
  const _CliUninstallSection();

  @override
  ConsumerState<_CliUninstallSection> createState() => _CliUninstallSectionState();
}

class _CliUninstallSectionState extends ConsumerState<_CliUninstallSection> {
  bool _reinstalling = false;
  bool _removingCli = false;
  bool _uninstalling = false;
  bool _keepMemory = true;
  bool _uninstallConfirm1 = false;
  bool _uninstallConfirm2 = false;

  Future<void> _reinstallCli() async {
    setState(() => _reinstalling = true);
    try {
      await ref.read(apiClientProvider).reinstallCli();
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('cli_reinstalled_msg'))),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('cli_error', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
    } finally {
      if (mounted) setState(() => _reinstalling = false);
    }
  }

  Future<void> _removeCli() async {
    final confirm = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('cli_remove_title')),
        content: Text(L10n.t('cli_remove_confirm_body')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: Text(L10n.t('cancel'))),
          TextButton(onPressed: () => Navigator.pop(ctx, true), child: Text(L10n.t('cli_remove_btn'))),
        ],
      ),
    );
    if (confirm != true) return;

    setState(() => _removingCli = true);
    try {
      await ref.read(apiClientProvider).removeCli();
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('cli_removed_msg'))),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('cli_error', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
    } finally {
      if (mounted) setState(() => _removingCli = false);
    }
  }

  Future<void> _uninstall() async {
    setState(() => _uninstalling = true);
    try {
      await ref.read(apiClientProvider).uninstallMemo(keepMemory: _keepMemory);
      if (mounted) {
        await _showUninstalledDialog();
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('uninstall_error', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
    } finally {
      if (mounted) {
        setState(() {
          _uninstalling = false;
          _uninstallConfirm1 = false;
          _uninstallConfirm2 = false;
        });
      }
    }
  }

  /// Memo's own working files (config/data, and on Linux/macOS the CLI +
  /// engine binaries) were just removed out from under this running
  /// process — the only sane next step is to close it. Signals the same
  /// way the wipe-data flow's restart dialog does.
  Future<void> _showUninstalledDialog() async {
    final theme = MemoTheme.of(context);
    await showDialog<void>(
      context: context,
      barrierDismissible: false,
      builder: (ctx) => AlertDialog(
        backgroundColor: theme.bgPanel,
        title: Text(
          L10n.t('uninstall_done_title'),
          style: TextStyle(color: theme.textMain, fontWeight: FontWeight.bold),
        ),
        content: Text(
          _keepMemory
              ? L10n.t('uninstall_done_body_keep')
              : L10n.t('uninstall_done_body_all'),
          style: TextStyle(color: theme.textDim, fontSize: 13),
        ),
        actions: [
          TextButton(
            onPressed: () async {
              await ref.read(apiClientProvider).shutdown();
              restartApp();
            },
            child: Text(
              L10n.t('close'),
              style: TextStyle(color: MemoTheme.accent, fontWeight: FontWeight.bold),
            ),
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    // Was `!kIsWeb && !Platform.isWindows`, which is true on Android and
    // iOS — so a phone showed "reinstall the CLI" for a binary that has no
    // home directory to live in and no terminal to run it from. See
    // cliInstallSupported.
    final showCliActions = cliInstallSupported;

    final backendUrl = ref.watch(apiClientProvider).baseUrl;
    if (!isAppOnMemosComputer(backendUrl)) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            L10n.t('uninstall_section_title'),
            style: TextStyle(fontSize: 14, fontWeight: FontWeight.w600, color: theme.textMain),
          ),
          const SizedBox(height: 12),
          Text(
            L10n.t('uninstall_client_only_note', {
              'host': Uri.tryParse(backendUrl)?.host ?? backendUrl,
            }),
            style: TextStyle(fontSize: 13, color: theme.textDim),
          ),
        ],
      );
    }

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          L10n.t('cli_section_title'),
          style: TextStyle(fontSize: 14, fontWeight: FontWeight.w600, color: theme.textMain),
        ),
        SizedBox(height: 12),

        if (showCliActions) ...[
          Card(
            child: ListTile(
              leading: _reinstalling
                  ? const SizedBox(width: 20, height: 20, child: CircularProgressIndicator(strokeWidth: 2))
                  : Icon(Icons.terminal, color: MemoTheme.accent),
              title: Text(L10n.t('cli_reinstall_title')),
              subtitle: Text(
                L10n.t('cli_reinstall_desc'),
                style: TextStyle(fontSize: 12, color: theme.textDim),
              ),
              onTap: _reinstalling ? null : _reinstallCli,
            ),
          ),
          const SizedBox(height: 12),
          Card(
            child: ListTile(
              leading: _removingCli
                  ? const SizedBox(width: 20, height: 20, child: CircularProgressIndicator(strokeWidth: 2))
                  : Icon(Icons.terminal_outlined, color: theme.textDim),
              title: Text(L10n.t('cli_remove_title')),
              subtitle: Text(
                L10n.t('cli_remove_desc'),
                style: TextStyle(fontSize: 12, color: theme.textDim),
              ),
              onTap: _removingCli ? null : _removeCli,
            ),
          ),
          const SizedBox(height: 24),
        ] else ...[
          Text(
            L10n.t('cli_windows_note'),
            style: TextStyle(fontSize: 12, color: theme.textDim),
          ),
          const SizedBox(height: 24),
        ],

        Text(
          L10n.t('uninstall_section_title'),
          style: TextStyle(fontWeight: FontWeight.bold, fontSize: 16, color: MemoTheme.warmBrown),
        ),
        SizedBox(height: 8),
        Text(
          L10n.t('uninstall_section_desc'),
          style: TextStyle(color: theme.textDim, fontSize: 13),
        ),
        SizedBox(height: 12),

        Card(
          child: SwitchListTile(
            title: Text(L10n.t('uninstall_keep_memory_title')),
            subtitle: Text(
              L10n.t('uninstall_keep_memory_desc'),
              style: TextStyle(fontSize: 12, color: theme.textDim),
            ),
            value: _keepMemory,
            onChanged: (v) => setState(() => _keepMemory = v),
            secondary: Icon(Icons.memory_rounded, color: MemoTheme.accent),
            activeThumbColor: MemoTheme.accent,
            inactiveThumbColor: theme.textDim,
            inactiveTrackColor: theme.bgHover,
            trackOutlineColor: WidgetStateProperty.all(theme.borderHover),
          ),
        ),
        SizedBox(height: 12),

        if (!_uninstallConfirm1)
          Card(
            child: ListTile(
              leading: Icon(Icons.delete_forever, color: MemoTheme.warmBrown),
              title: Text(L10n.t('uninstall_section_title'), style: TextStyle(color: MemoTheme.warmBrown)),
              subtitle: Text(
                L10n.t('backup_wipe_irreversible'),
                style: TextStyle(fontSize: 12, color: theme.textDim),
              ),
              trailing: Icon(Icons.warning_amber, color: MemoTheme.warmBrown),
              onTap: () => setState(() => _uninstallConfirm1 = true),
            ),
          ),
        if (_uninstallConfirm1 && !_uninstallConfirm2)
          Card(
            color: MemoTheme.warmBrown.withValues(alpha: 0.08),
            child: ListTile(
              leading: Icon(Icons.delete_forever, color: Colors.redAccent),
              title: Text(L10n.t('backup_wipe_confirm_title'), style: TextStyle(color: Colors.redAccent)),
              subtitle: Text(
                _keepMemory
                    ? L10n.t('uninstall_confirm2_body_keep')
                    : L10n.t('uninstall_confirm2_body_all'),
                style: TextStyle(fontSize: 12, color: theme.textDim),
              ),
              trailing: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  IconButton(
                    icon: Icon(Icons.close, color: theme.textDim),
                    onPressed: () => setState(() {
                      _uninstallConfirm1 = false;
                      _uninstallConfirm2 = false;
                    }),
                  ),
                  Icon(Icons.warning, color: Colors.redAccent),
                ],
              ),
              onTap: () => setState(() => _uninstallConfirm2 = true),
            ),
          ),
        if (_uninstallConfirm2)
          Card(
            color: MemoTheme.red.withValues(alpha: 0.12),
            child: ListTile(
              leading: _uninstalling
                  ? const SizedBox(width: 20, height: 20, child: CircularProgressIndicator(strokeWidth: 2))
                  : Icon(Icons.delete_sweep, color: MemoTheme.red),
              title: Text(L10n.t('cli_remove_btn'), style: TextStyle(color: MemoTheme.red, fontWeight: FontWeight.bold)),
              subtitle: Text(
                L10n.t('uninstall_final_irreversible'),
                style: TextStyle(fontSize: 12, color: theme.textDim),
              ),
              trailing: IconButton(
                icon: Icon(Icons.close, color: theme.textDim),
                onPressed: () => setState(() {
                  _uninstallConfirm1 = false;
                  _uninstallConfirm2 = false;
                }),
              ),
              onTap: _uninstalling ? null : _uninstall,
            ),
          ),
      ],
    );
  }
}

/// One selectable card in the mascot-skin picker (general_tab.dart) — a
/// live [MemoMascot] preview (idle mood, always breathing/blinking) plus a
/// label, highlighted when [selected]. Tapping an already-selected card is
/// harmless (setSkin just re-writes the same value).
class _MascotSkinOption extends StatelessWidget {
  final MascotSkin skin;
  final String label;
  final bool selected;
  final VoidCallback onTap;

  const _MascotSkinOption({
    required this.skin,
    required this.label,
    required this.selected,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 150),
        padding: const EdgeInsets.symmetric(vertical: 16),
        decoration: BoxDecoration(
          color: theme.bgPanel,
          borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
          border: Border.all(
            color: selected ? MemoTheme.accent : theme.borderSoft,
            width: selected ? 2 : 1,
          ),
        ),
        child: Column(
          children: [
            SizedBox(
              height: 72,
              child: Center(child: MemoMascot(skin: skin, size: 64)),
            ),
            SizedBox(height: 8),
            Text(
              label,
              style: TextStyle(
                fontSize: 13,
                fontWeight: selected ? FontWeight.w600 : FontWeight.w400,
                color: selected ? theme.textMain : theme.textDim,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// How long one agent answer may take. Shows nothing while the value is not
/// known (an older backend has no such setting).
class _AgentTurnLimitCard extends ConsumerWidget {
  const _AgentTurnLimitCard();

  static const _choices = [10, 20, 30, 60, 120, 240, 0];

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final minutes = ref.watch(agentTurnLimitProvider).valueOrNull;
    if (minutes == null) return const SizedBox.shrink();
    final theme = MemoTheme.of(context);
    final choices = [if (!_choices.contains(minutes)) minutes, ..._choices];
    return Padding(
      padding: const EdgeInsets.only(top: 16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            L10n.t('agent_turn_limit_section'),
            style: TextStyle(
              fontSize: 14,
              fontWeight: FontWeight.w600,
              color: theme.textMain,
            ),
          ),
          const SizedBox(height: 12),
          Container(
            padding: const EdgeInsets.all(16),
            decoration: BoxDecoration(
              color: theme.bgPanel,
              borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
              border: Border.all(color: theme.borderSoft),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  L10n.t('agent_turn_limit_title'),
                  style: TextStyle(fontSize: 14, color: theme.textMain),
                ),
                const SizedBox(height: 4),
                Text(
                  L10n.t('agent_turn_limit_desc'),
                  style: TextStyle(fontSize: 12, color: theme.textDim),
                ),
                const SizedBox(height: 8),
                DropdownButton<int>(
                  value: minutes,
                  dropdownColor: theme.bgPanel.withValues(alpha: 1.0),
                  items: [
                    for (final n in choices)
                      DropdownMenuItem(
                        value: n,
                        child: Text(
                          n == 0
                              ? L10n.t('agent_turn_limit_none')
                              : L10n.t('agent_turn_limit_minutes', {'n': '$n'}),
                        ),
                      ),
                  ],
                  onChanged: (n) => _set(context, ref, n),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Future<void> _set(BuildContext context, WidgetRef ref, int? minutes) async {
    if (minutes == null) return;
    // Read before the await: the card may be gone when the answer arrives.
    final errors = ref.read(errorMessageProvider.notifier);
    final container = ProviderScope.containerOf(context, listen: false);
    try {
      await ref.read(apiClientProvider).setAgentTurnLimit(minutes);
    } catch (e) {
      errors.state =
          L10n.t('agent_turn_limit_error', {'e': FriendlyError.describeGeneric(e)});
    }
    container.invalidate(agentTurnLimitProvider);
  }
}
