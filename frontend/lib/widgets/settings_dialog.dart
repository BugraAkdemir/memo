import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_svg/flutter_svg.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../core/top_messenger.dart';
import '../providers/permissions_provider.dart';
import '../providers/settings_provider.dart';
import 'model_sources_card.dart';
import 'setup/model_store_dialog.dart';
import 'settings/settings_search.dart';
import 'settings/tabs/appearance_tab.dart';
import 'settings/tabs/general_tab.dart';
import 'settings/tabs/system_prompt_tab.dart';
import 'settings/tabs/incognito_prompt_tab.dart';
import 'settings/tabs/memory_tab.dart';
import 'settings/tabs/memory_import_tab.dart';
import 'settings/tabs/dream_tab.dart';
import 'settings/tabs/providers_tab.dart';
import 'settings/tabs/cli_connections_tab.dart';
import 'settings/tabs/orchestra_tab.dart';
import 'settings/tabs/agent_permissions_tab.dart';
import 'settings/tabs/learning_tab.dart';
import 'settings/tabs/mood_tab.dart';
import 'settings/tabs/skills_tab.dart';
import 'settings/tabs/gpu_config_tab.dart';
import 'settings/tabs/backup_restore_tab.dart';
import 'settings/tabs/remote_access_tab.dart';
import 'settings/tabs/accounts_tab.dart';
import 'settings/tabs/beta_features_tab.dart';
import 'settings/tabs/about_tab.dart';
import 'settings/tabs/taskloop_tab.dart';
import 'settings/tabs/stats_tab.dart';
import 'settings/tabs/report_bug_tab.dart';
import 'settings/tabs/whatsapp_tab.dart';
import 'settings/tabs/telegram_tab.dart';
import 'settings/tabs/live_mode_tab.dart';
import 'settings/tabs/subscriptions_tab.dart';
import 'settings/tabs/web_chat_tab.dart';
import 'settings/tabs/privacy_tab.dart';
import 'settings/tabs/mail_autonomy_tab.dart';
import 'settings/tabs/code_submode_prompts_tab.dart';

/// Settings dialog: a searchable, grouped rail on the left, tab content on
/// the right. Redesigned (v3.3.4) from a single flat list of 20
/// identically-weighted rows — which read as cluttered and cramped no
/// matter the dialog size — into a small number of labeled groups plus a
/// search box, so scanning/finding a specific setting doesn't mean reading
/// 20 rows top to bottom every time.
class SettingsDialog extends ConsumerStatefulWidget {
  const SettingsDialog({super.key, this.initialTab = 0});

  /// Which tab to open on. Lets a caller elsewhere in the app (e.g. a
  /// "server unreachable" screen offering to change the backend URL) land
  /// the user directly on the relevant tab instead of always the first one.
  final int initialTab;

  /// Index of the API Providers tab.
  static const providersTabIndex = 5;

  /// Index of the Remote Access tab in [_SettingsDialogState._tabs] — kept
  /// here as a named constant so callers outside this file don't have to
  /// hardcode the position of one entry in that list.
  static const remoteAccessTabIndex = 15;

  /// Index of the Learning tab, where the decision model is chosen.
  static const learningTabIndex = 9;

  /// Index of the WhatsApp tab — used by AppShell's launchpad "Connect
  /// WhatsApp" card, which used to jump to a dedicated nav tab that no
  /// longer exists (folded into Settings, see whatsapp_tab.dart's doc
  /// comment for why).
  static const whatsAppTabIndex = 22;

  /// Index of the Telegram tab — same group as WhatsApp's, for the same
  /// "chat with Memo through another app" purpose.
  static const telegramTabIndex = 23;

  /// Index of the General tab.
  static const generalTabIndex = 0;

  /// Index of the Memory tab.
  static const memoryTabIndex = 3;

  /// Index of the Appearance tab.
  static const appearanceTabIndex = 30;

  /// Index of the Live Mode tab — graduated out of Beta Features (16) into
  /// its own standalone tab, see docs/plans/PLAN_live_mode_v2.md.
  static const liveModeTabIndex = 24;

  /// Every page this account can open, as (index, name), in the order of the
  /// rail. For the command palette.
  static List<(int, String)> pages(WidgetRef ref) {
    final hidden = _SettingsDialogState._hiddenTabIndices(
      ref,
      beta: ref.read(betaEnabledProvider),
    );
    return [
      for (final (_, tabs) in _SettingsDialogState._groups)
        for (final tab in tabs)
          if (!hidden.contains(tab))
            (tab, L10n.t(_SettingsDialogState._tabKeys[tab])),
    ];
  }

  /// Index of the tab where a kind of model is set up. The local ones have no
  /// tab of their own (they are in the model store): this is the engine's.
  static int tabOf(ModelSource source) => switch (source) {
    ModelSource.apiKey => 5,
    ModelSource.subscription => 25,
    ModelSource.cliAgent => 6,
    ModelSource.local => 12,
  };

  @override
  ConsumerState<SettingsDialog> createState() => _SettingsDialogState();
}

class _SettingsDialogState extends ConsumerState<SettingsDialog> {
  late int _activeTab = widget.initialTab;
  final _searchController = TextEditingController();
  String _searchQuery = '';

  /// The section of the General tab a search hit asked for.
  GeneralSection? _generalSection;

  /// The dialog's own messenger: while Settings is open, app-wide messages
  /// (errorMessageProvider) are shown in it, above the window.
  final _messengerKey = GlobalKey<ScaffoldMessengerState>();

  @override
  void initState() {
    super.initState();
    TopMessenger.add(_messengerKey);
  }

  static const _tabIcons = [
    'lib/icon/slash/gear.svg',
    'lib/icon/slash/chat-text.svg',
    'lib/icon/slash/eye-slash.svg',
    'lib/icon/slash/brain.svg',
    'lib/icon/slash/translate.svg',
    'lib/icon/slash/plug.svg',
    'lib/icon/slash/terminal-window.svg', // CLI Bağlantıları
    'lib/icon/slash/music-notes.svg',
    'lib/icon/slash/shield-check.svg',
    'lib/icon/slash/lightbulb.svg',
    'lib/icon/slash/arrows-left-right.svg',
    'lib/icon/slash/puzzle-piece.svg',
    'lib/icon/slash/cpu.svg',
    'lib/icon/slash/chart-bar.svg',
    'lib/icon/slash/archive.svg',
    'lib/icon/slash/globe.svg',
    'lib/icon/slash/flask.svg', // Beta features
    'lib/icon/slash/info.svg',
    'lib/icon/slash/list-checks.svg',
    'lib/icon/slash/wrench.svg',
    'lib/icon/slash/people.svg',
    'lib/icon/slash/moon-stars.svg', // Dream
    'lib/icon/slash/whatsapp-logo.svg', // WhatsApp
    'lib/icon/slash/telegram-logo.svg', // Telegram
    'lib/icon/slash/microphone.svg', // Live Mode
    'lib/icon/slash/key.svg', // Subscriptions
    'lib/icon/slash/code.svg', // Code Mode Prompts
    'lib/icon/slash/globe.svg', // Web chat (Beta)
    'lib/icon/slash/shield-check.svg', // Privacy
    'lib/icon/slash/chat-text.svg', // Mail and autonomy
    'lib/icon/slash/palette.svg', // Appearance
  ];

  /// Tab indices grouped under an eyebrow header, in sidebar display order.
  /// Every index 0..30 must appear exactly once — covered by
  /// settings_dialog_test.dart's group-coverage test.
  static const _groups = [
    ('settings_group_general', [0, 30, 24, 28]),
    ('settings_group_providers', [5, 25, 6, 27]),
    ('settings_group_prompts', [1, 2, 26, 10]),
    ('settings_group_memory', [3, 21, 9, 4]),
    ('settings_group_agents', [8, 11, 18, 7]),
    ('settings_group_channels', [22, 23, 29]),
    ('settings_group_system', [12, 14, 15, 20, 13]),
    ('settings_group_other', [16, 19, 17]),
  ];

  static const _tabKeys = [
    'general',
    'system_prompt',
    'incognito_prompt',
    'memory',
    'tab_memory_import',
    'tab_providers',
    'tab_cli_connections',
    'tab_orchestra',
    'tab_agent_permissions',
    'tab_learning',
    'tab_mood',
    'tab_skills',
    'tab_gpu_config',
    'tab_stats',
    'backup',
    'remote_access',
    'tab_beta_features',
    'about',
    'tab_taskloop',
    'tab_report_bug',
    'tab_accounts',
    'tab_dream',
    'tab_whatsapp',
    'tab_telegram',
    'tab_live_mode',
    'tab_subscriptions',
    'code_submode_prompts_tab_title',
    'tab_web_chat',
    'tab_privacy',
    'mail_autonomy_tab',
    'tab_appearance',
  ];

  List<String> get _tabs => [for (final key in _tabKeys) L10n.t(key)];

  /// Tab indices hidden for the current session's account permissions
  /// (Faz 5.1.1, yapacam.md) — e.g. a "user" account without the Models
  /// permission never sees the Providers tab. Empty (nothing hidden) for
  /// local desktop use and any admin session, since readMyPermissions
  /// fails open to everything true whenever the saved role isn't exactly
  /// "user" — see that function's own doc comment.
  ///
  /// Beta-only tabs are absent, not disabled, while Beta Features is off: the
  /// web chat tab has no row in the rail and no search hit until it is on.
  static Set<int> _hiddenTabIndices(WidgetRef ref, {required bool beta}) {
    final perms = readMyPermissions(ref.read(prefsProvider));
    final hidden = <int>{};
    if (ref.read(prefsProvider).getString('memo_session_role') == 'user') {
      // Settings that count for everybody who uses this Memo: the backend
      // takes a change only from an admin, so a switch here could only fail.
      // Mail and autonomy, System Prompt, Incognito Prompt, Code Mode Prompts,
      // Mood, Learning, Orchestra, Backup, Beta Features.
      hidden.addAll([29, 1, 2, 26, 10, 9, 7, 14, 16]);
    }
    if (!perms.agent) hidden.addAll([8, 18, 24]); // Agent, Task Loop, Live Mode
    if (!perms.models) hidden.addAll([5, 12]); // Providers, model engine
    if (!perms.memory) {
      hidden.addAll([3, 4, 21]);
    } // Memory, Memory Import, Dream
    if (!perms.whatsapp) hidden.add(22);
    if (!perms.telegram) hidden.add(23);
    if (!perms.models) hidden.add(25); // Subscriptions
    if (!perms.models) hidden.add(27); // Web chat
    if (!beta) hidden.add(27); // Web chat is a Beta feature
    return hidden;
  }

  @override
  void dispose() {
    TopMessenger.remove(_messengerKey);
    _searchController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    ref.watch(localeProvider);
    final tabs = _tabs;
    final hidden = _hiddenTabIndices(ref, beta: ref.watch(betaEnabledProvider));
    var tabIndex = _activeTab.clamp(0, tabs.length - 1);
    // Land somewhere visible if the requested/previously-active tab is one
    // this account's permissions hide — General (0) is never gated.
    if (hidden.contains(tabIndex)) tabIndex = 0;
    final theme = MemoTheme.of(context);

    final screenSize = MediaQuery.of(context).size;
    // Below this, a 216px rail beside the content leaves too little room for
    // the tab bodies to be usable at all, so the rail moves into a drawer
    // (same pattern as ChatScreen's sidebar).
    final narrow = screenSize.width < 640;
    // Dialog's own default insetPadding eats 40px per side; on a phone that
    // is a sixth of the screen, so shrink it when narrow.
    final inset = EdgeInsets.symmetric(
      horizontal: narrow ? 8 : 40,
      vertical: narrow ? 12 : 24,
    );
    // Fixed once computed from the viewport, so the Row below (sidebar +
    // content) always lays out against a stable width regardless of how
    // small the actual window gets — the inner layout can't RenderFlex
    // overflow from a shrinking screen, only the dialog's own size adapts.
    //
    // The trailing clamps are the fix for a real bug: the 400x440 lower
    // bounds were applied unconditionally, so on a 375px-wide phone the
    // dialog asked for 400px inside a viewport that (after insetPadding)
    // only had ~295px — it rendered wider than the screen with its right
    // edge, including the tab content, simply cut off. A minimum is only
    // meaningful up to what actually exists.
    final availableWidth = screenSize.width - inset.horizontal;
    final availableHeight = screenSize.height - inset.vertical;
    final dialogWidth = math.min(
      (screenSize.width * 0.85).clamp(400.0, 1040.0),
      availableWidth,
    );
    final dialogHeight = math.min(
      (screenSize.height * 0.85).clamp(440.0, 760.0),
      availableHeight,
    );

    // ScaffoldMessenger + Scaffold so tab SnackBars (ScaffoldMessenger.of)
    // render ON TOP of this modal Dialog instead of behind it on the root
    // Scaffold (BUG-M2). MemoryImportTab already uses an inline banner for the
    // same reason; this covers every other tab without rewriting each one.
    // The search box + grouped tab rail, shared by both layouts: inline in
    // a 216px column when wide, inside the drawer when narrow.
    Widget rail({required bool inDrawer}) => Container(
          decoration: BoxDecoration(
            color: theme.bgPanel.withValues(alpha: inDrawer ? 1.0 : 0.5),
            border: inDrawer
                ? null
                : Border(right: BorderSide(color: theme.borderSoft)),
          ),
          child: Column(
            children: [
              _SettingsSearchField(
                controller: _searchController,
                onChanged: (v) => setState(() => _searchQuery = v),
              ),
              Expanded(
                child: _SettingsRail(
                  tabs: tabs,
                  tabKeys: _tabKeys,
                  tabIcons: _tabIcons,
                  groups: _groups,
                  hidden: hidden,
                  query: _searchQuery,
                  activeIndex: tabIndex,
                  onSelect: (i, section) {
                    setState(() {
                      _activeTab = i;
                      _generalSection = section;
                    });
                    // Picking a tab is the drawer's whole purpose — leaving
                    // it open would just cover the content it selected.
                    if (inDrawer) Navigator.of(context).pop();
                  },
                ),
              ),
            ],
          ),
        );

    return Dialog(
      backgroundColor: theme.bgApp,
      insetPadding: inset,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
      ),
      child: Container(
        width: dialogWidth,
        height: dialogHeight,
        clipBehavior: Clip.antiAlias,
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
        ),
        child: ScaffoldMessenger(
          key: _messengerKey,
          child: Scaffold(
              backgroundColor: theme.bgApp,
              drawer: narrow
                  ? Drawer(child: SafeArea(child: rail(inDrawer: true)))
                  : null,
              body: Column(
                children: [
                  Container(
                    height: 56,
                    padding: EdgeInsets.symmetric(horizontal: narrow ? 8 : 24),
                    decoration: BoxDecoration(
                      color: theme.bgPanel,
                      border:
                          Border(bottom: BorderSide(color: theme.borderSoft)),
                    ),
                    child: Row(
                      children: [
                        if (narrow) ...[
                          // Builder so Scaffold.of() resolves the Scaffold
                          // just above — build()'s own context is its
                          // ancestor and would find the app's root one
                          // instead (or throw, as it did first time round).
                          Builder(
                            builder: (ctx) => IconButton(
                              icon: const Icon(Icons.menu, size: 20),
                              tooltip: L10n.t('settings_open_sections'),
                              color: theme.textMain,
                              onPressed: () => Scaffold.of(ctx).openDrawer(),
                            ),
                          ),
                          const SizedBox(width: 4),
                        ],
                        Expanded(
                          child: Text(
                            // Which section is open matters more than the
                            // word "Settings" once the rail is hidden.
                            narrow ? tabs[tabIndex] : L10n.t('settings'),
                            style: TextStyle(
                              fontSize: 16,
                              fontWeight: FontWeight.w600,
                              color: theme.textMain,
                            ),
                            overflow: TextOverflow.ellipsis,
                          ),
                        ),
                        IconButton(
                          icon: const Icon(Icons.close, size: 20),
                          onPressed: () => Navigator.of(context).pop(),
                          color: theme.textDim,
                        ),
                      ],
                    ),
                  ),
                  Expanded(
                    child: narrow
                        ? Container(
                            color: theme.bgApp,
                            child: _buildTabContent(tabIndex),
                          )
                        : Row(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: [
                              SizedBox(
                                width: 216,
                                child: rail(inDrawer: false),
                              ),
                              Expanded(
                                child: Container(
                                  color: theme.bgApp,
                                  child: _buildTabContent(tabIndex),
                                ),
                              ),
                            ],
                          ),
                  ),
                ],
              ),
          ),
        ),
      ),
    );
  }

  void _openSource(ModelSource source) {
    if (source == ModelSource.local) {
      showSetupModelStore(context);
    } else {
      setState(() => _activeTab = SettingsDialog.tabOf(source));
    }
  }

  Widget _buildTabContent(int index) {
    switch (index) {
      case 0:
        return GeneralTab(
          key: ValueKey(_generalSection),
          initialSection: _generalSection,
        );
      case 1: return SystemPromptTab();
      case 2: return IncognitoPromptTab();
      case 3: return MemoryTab();
      case 4: return MemoryImportTab();
      case 5: return ProvidersTab(onOpenSource: _openSource);
      case 6: return CLIConnectionsTab(onOpenSource: _openSource);
      case 7: return OrchestraTab();
      case 8: return AgentPermissionsTab();
      case 9: return LearningTab();
      case 10: return MoodTab();
      case 11: return SkillsTab();
      case 12: return GpuConfigTab();
      case 13: return StatsTab();
      case 14: return BackupRestoreTab();
      case 15: return RemoteAccessTab();
      case 16: return BetaFeaturesTab();
      case 17: return AboutTab();
      case 18: return TaskLoopTab();
      case 19: return ReportBugTab();
      case 20: return AccountsTab();
      case 21: return DreamTab();
      case 22: return const WhatsAppTab();
      case 23: return const TelegramTab();
      case 24: return const LiveModeTab();
      case 25: return SubscriptionsTab(onOpenSource: _openSource);
      case 26: return const CodeSubModePromptsTab();
      case 27: return const WebChatTab();
      case 28: return const PrivacyTab();
      case 29: return const MailAutonomyTab();
      case 30: return const AppearanceTab();
      default: return const SizedBox.shrink();
    }
  }
}

/// Compact search box pinned above the grouped rail — the redesign's answer
/// to 20 rows with no way to jump straight to one whose name you remember
/// (or don't: filtering by what you can see still narrows the scan).
class _SettingsSearchField extends StatelessWidget {
  final TextEditingController controller;
  final ValueChanged<String> onChanged;

  const _SettingsSearchField({required this.controller, required this.onChanged});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 12, 12, 8),
      child: TextField(
        controller: controller,
        onChanged: onChanged,
        style: TextStyle(fontSize: 13, color: theme.textMain),
        decoration: InputDecoration(
          isDense: true,
          hintText: L10n.t('settings_search_hint'),
          hintStyle: TextStyle(fontSize: 13, color: theme.textDim),
          prefixIcon: Icon(Icons.search_rounded, size: 16, color: theme.textDim),
          prefixIconConstraints: const BoxConstraints(minWidth: 32, minHeight: 16),
          contentPadding: const EdgeInsets.symmetric(vertical: 9),
          filled: true,
          fillColor: theme.bgElement,
          border: OutlineInputBorder(
            borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
            borderSide: BorderSide.none,
          ),
          enabledBorder: OutlineInputBorder(
            borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
            borderSide: BorderSide.none,
          ),
          focusedBorder: OutlineInputBorder(
            borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
            borderSide: BorderSide(color: MemoTheme.accent, width: 1.5),
          ),
        ),
      ),
    );
  }
}

/// The grouped, filterable list of settings tabs — group headers are plain
/// labels (not tappable, not numbered: there is no sequence here, order is
/// just topical clustering) so the eye can skip straight to a cluster
/// instead of reading 20 same-weight rows in a row.
class _SettingsRail extends StatelessWidget {
  final List<String> tabs;
  final List<String> tabKeys;
  final List<String> tabIcons;
  final List<(String, List<int>)> groups;
  final Set<int> hidden;
  final String query;
  final int activeIndex;
  final void Function(int tab, GeneralSection? section) onSelect;

  const _SettingsRail({
    required this.tabs,
    required this.tabKeys,
    required this.tabIcons,
    required this.groups,
    required this.hidden,
    required this.query,
    required this.activeIndex,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final children = <Widget>[];
    for (final (titleKey, indices) in groups) {
      final rows = <Widget>[];
      for (final i in indices) {
        if (hidden.contains(i)) continue;
        final hit = searchSettingsTab(
          tab: i,
          title: tabs[i],
          titleKey: tabKeys[i],
          query: query,
        );
        if (hit == null) continue;
        rows.add(_SettingsTabRow(
          label: tabs[i],
          reason: hit.reason,
          icon: tabIcons[i],
          isActive: activeIndex == i,
          onTap: () => onSelect(i, hit.section),
        ));
      }
      if (rows.isEmpty) continue;
      children.add(_GroupHeader(L10n.t(titleKey)));
      children.addAll(rows);
      children.add(const SizedBox(height: 10));
    }

    if (children.isEmpty) {
      return Padding(
        padding: const EdgeInsets.all(20),
        child: Text(
          L10n.t('settings_search_no_results'),
          style: TextStyle(fontSize: 12, color: theme.textDim),
        ),
      );
    }

    return ListView(
      key: const Key('settingsRailList'),
      padding: const EdgeInsets.only(bottom: 12),
      children: children,
    );
  }
}

class _GroupHeader extends StatelessWidget {
  final String label;
  const _GroupHeader(this.label);

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 6),
      child: Text(
        label,
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: TextStyle(
          fontSize: 10.5,
          fontWeight: FontWeight.w700,
          letterSpacing: 0.6,
          color: theme.textDim,
        ),
      ),
    );
  }
}

class _SettingsTabRow extends StatelessWidget {
  final String label;

  /// Why the page answers the search, when its name alone does not say it.
  final String? reason;
  final String icon;
  final bool isActive;
  final VoidCallback onTap;

  const _SettingsTabRow({
    required this.label,
    this.reason,
    required this.icon,
    required this.isActive,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final iconColor = isActive ? MemoTheme.accent : theme.textDim;
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 1),
      child: Material(
        color: Colors.transparent,
        child: InkWell(
          onTap: onTap,
          borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 9),
            decoration: BoxDecoration(
              color: isActive ? MemoTheme.accentMuted : Colors.transparent,
              borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
            ),
            child: Row(
              children: [
                SizedBox(
                  width: 17,
                  height: 17,
                  child: SvgPicture.asset(
                    icon,
                    colorFilter: ColorFilter.mode(iconColor, BlendMode.srcIn),
                  ),
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        label,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 13,
                          fontWeight:
                              isActive ? FontWeight.w600 : FontWeight.w500,
                          color: isActive ? theme.textMain : theme.textSecondary,
                        ),
                      ),
                      if (reason != null)
                        Text(
                          L10n.t('settings_search_match', {'what': reason!}),
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 11.5, color: theme.textDim),
                        ),
                    ],
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
