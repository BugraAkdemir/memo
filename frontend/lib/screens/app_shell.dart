import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/calendar_reminder_bridge.dart';
import '../core/desktop_link.dart';
import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/notification_service.dart';
import '../core/platform_capabilities.dart';
import '../core/startup_timing.dart';
import '../core/system_install.dart';
import '../core/theme.dart';
import '../core/top_messenger.dart';
import '../models/agent.dart';
import '../providers/settings_provider.dart';
import '../providers/auth_gate_provider.dart';
import '../providers/chat_provider.dart';
import '../providers/data_notice_provider.dart';
import '../providers/gate_guard.dart';
import '../providers/image_config_provider.dart';
import '../providers/learning_provider.dart';
import '../providers/message_reading_provider.dart';
import '../providers/models_provider.dart';
import '../providers/new_chat_provider.dart';
import '../providers/orchestra_provider.dart';
import '../providers/pause_provider.dart';
import '../providers/permissions_provider.dart';
import '../providers/provider_provider.dart';
import '../providers/skill_provider.dart';
import '../providers/tasklist_provider.dart';
import '../providers/taskloop_settings_provider.dart';
import '../providers/whatsapp_provider.dart';
import '../providers/swarm_provider.dart';
import '../providers/agent_provider.dart';
import '../providers/mail_provider.dart';
import '../utils/tool_names.dart';
import '../widgets/command_palette.dart';
import '../widgets/model_sources_card.dart';
import '../widgets/settings_dialog.dart';
import '../widgets/memo_mascot.dart';
import '../widgets/pause_strip.dart';
import '../widgets/twin_reminder_card.dart';
import '../widgets/llama_installer_view.dart';
import '../widgets/backend_unreachable_view.dart';
import '../widgets/data_notice_card.dart';
import '../widgets/auth_gate_overlay.dart';
import '../widgets/mobile_connect_screen.dart';
import '../widgets/setup_wizard_view.dart';
import '../widgets/update_prompt.dart';
import '../widgets/version_banner.dart';
import '../providers/update_provider.dart';
import '../widgets/calendar_notice_card.dart';
import '../widgets/message_reading_notice.dart';
import '../widgets/proactive_suggestion_banner.dart';
import '../widgets/notice_card.dart';
import '../widgets/reminder_card.dart';
import '../widgets/routine_notice_card.dart';
import '../widgets/engine_strip.dart';
import '../widgets/launchpad_view.dart';
import '../widgets/orchestra_config_dialog.dart';
import '../widgets/spotlight_tour.dart';
import '../widgets/glass_surface.dart';
import '../widgets/chat_sidebar.dart';
import '../widgets/agent/permission_dialog.dart';
import '../widgets/memory/forget_dialog.dart';
import 'chat_screen.dart';
import 'model_store_screen.dart';
import 'calendar_screen.dart';
import 'routines_screen.dart';
import 'developer_screen.dart';
import 'swarm_screen.dart';
import 'mail_screen.dart';
import '../core/app_restart.dart';
import '../widgets/mcp/mcp_approval_watcher.dart';

/// Tracks which main tab is currently selected
/// (0=chat 1=agent 2=models 3=calendar 4=routines 5=developer 6=swarm).
/// WhatsApp used to be a top-level tab here (a "Connections" screen wrapping
/// it) — folded into Settings instead (see settings/tabs/whatsapp_tab.dart's
/// doc comment: the dedicated messaging UI was redundant with the agent's
/// whatsapp_send tool + the self-chat assistant, and being a pushed/popped
/// route caused a real mount/dispose race, reported live). Tasks are not a
/// top-level tab either — they're opened from within the Agent screen (a
/// task list is always bound to a specific agent chat, so it makes no sense
/// to reach it from a global nav item that could be visited from the plain
/// Chat tab too). Swarm (index 6) is Beta-only and additionally hidden on
/// macOS (no rpc-server binary in the Mac release — see PLAN_memo_swarm.md).
/// Voice Live Mode used to be a separate tab here too — moved into the
/// normal chat input bar instead (see providers/voice_mode_provider.dart and
/// chat_input.dart's mic-adjacent toggle button), since talking to Memo and
/// typing to Memo are the same conversation, not two different screens.
final activeTabProvider = StateProvider<int>((ref) => 0);

/// CalendarScreen's slot in the IndexedStack below. CalendarScreen reads
/// activeTabProvider to know when it is on screen; it used to compare with
/// a literal 4 (Routines), so its refresh never ran while it was visible.
const calendarTabIndex = 3;

/// RoutinesScreen's slot, for the same reason.
const routinesTabIndex = 4;

/// Main app shell — NavRail + content area.
class AppShell extends ConsumerStatefulWidget {
  const AppShell({super.key});

  @override
  ConsumerState<AppShell> createState() => _AppShellState();
}

class _AppShellState extends ConsumerState<AppShell> {
  // 0=chat 1=agent 2=models 3=calendar 4=routines 5=developer 6=swarm 7=mail
  int _currentIndex = 0;
  // Defer building secondary tabs until first visit, then cache in IndexedStack
  // so switching back preserves scroll/form state without paying launch cost.
  final Set<int> _visitedTabs = {0};
  bool _showLaunchpad = false;
  bool _showTour = false;

  // Auto-quit: arka uca 3 ardışık denemede ulaşılamazsa frontend kendini kapatır.
  // Eski sistemlerde iki kere tıklanıp backend kapatılınca öksüz kalan
  // frontend'in sonsuza kadar açık kalmasını engeller.
  int _consecutiveBackendFailures = 0;
  bool _hasEverConnectedToBackend = false;
  bool _backendDeadDialogShown = false;

  final _navKeys = List.generate(8, (_) => GlobalKey());

  // Lets the floating mobile-nav button (see _buildMobileNavButton) open
  // this Scaffold's drawer without needing a descendant BuildContext —
  // it's built directly inside this same build() call, above the Scaffold
  // itself, so Scaffold.of(context) isn't reachable from there.
  final GlobalKey<ScaffoldState> _scaffoldKey = GlobalKey<ScaffoldState>();

  @override
  void dispose() {
    HardwareKeyboard.instance.removeHandler(_handleKey);
    onChatFromDesktop(null);
    super.dispose();
  }

  /// Ctrl+K / Cmd+K, wherever the focus is. A keyboard handler and not a
  /// Shortcuts widget: that one only hears keys while something inside the
  /// shell has the focus.
  bool _handleKey(KeyEvent event) {
    if (!isPaletteShortcut(event) || !mounted) return false;
    // A window on top, the setup and the sign-in screen come first.
    if (!(ModalRoute.of(context)?.isCurrent ?? true) || !_canOpenPalette) return false;
    _openPalette();
    return true;
  }

  bool get _canOpenPalette =>
      ref.read(setupCompleteProvider) &&
      !authGateBlocked(ref.read(authGateProvider).valueOrNull) &&
      !_showLaunchpad &&
      !_showTour;

  void _openPalette() {
    unawaited(showCommandPalette(
      context,
      paletteItems(
        context,
        ref,
        openTab: _handleTabChange,
        switchModel: () {
          final width = MediaQuery.sizeOf(context).width;
          QuickModelDropdown.openMenu(
            context,
            ref,
            anchor: Rect.fromLTWH(0, 0, (width + 360) / 2, 66),
          );
        },
      ),
    ));
  }

  @override
  void initState() {
    super.initState();
    HardwareKeyboard.instance.addHandler(_handleKey);
    onChatFromDesktop((id) async {
      if (mounted) await _openChat(id);
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      StartupTiming.instance.mark('first_frame_rasterized');
      StartupTiming.instance.reportOnce();
      if (!mounted) return;
      if (!ref.read(setupCompleteProvider)) return;
      final chat = takeChatAtStart();
      if (chat.isNotEmpty) {
        unawaited(_openChat(chat));
        return;
      }
      _checkOnboarding();
      _startFreshChatOnLaunch();
    });
  }

  /// Shows a chat the desktop asked for, where the person already wrote with Memo.
  /// The first-run overview would cover it, so it is over.
  Future<void> _openChat(String id) async {
    final page = desktopPage(id);
    if (page != null) return _openPage(page);
    setState(() => _showLaunchpad = _showTour = false);
    _handleTabChange(0);
    if (!ref.read(launchpadSeenProvider)) {
      unawaited(ref.read(launchpadSeenProvider.notifier).markSeen());
    }
    try {
      await ref.read(activeChatIdProvider.notifier).switchTo(id);
      if (!mounted) return;
      ref.invalidate(chatListProvider); // it may be newer than the list
      ref.read(composerFocusRequestProvider.notifier).state++;
    } catch (e) {
      debugPrint('app_shell: could not open the chat of the desktop: '
          '${FriendlyError.describeGeneric(e)}');
    }
  }

  /// Shows a page the desktop asked for. The first login leads there when somebody
  /// chose a subscription in the setup of the system: closing it puts the sign-in off.
  Future<void> _openPage(String page) async {
    setState(() => _showLaunchpad = _showTour = false);
    if (!ref.read(launchpadSeenProvider)) {
      unawaited(ref.read(launchpadSeenProvider.notifier).markSeen());
    }
    if (page != 'subscriptions') return;
    await showDialog<void>(
      context: context,
      builder: (_) => SettingsDialog(
        initialTab: SettingsDialog.tabOf(ModelSource.subscription),
      ),
    );
  }

  /// Every cold start opens a brand-new, empty chat instead of silently
  /// resuming whatever chat — possibly still in Claude Code CLI / Codex CLI
  /// mode — was last active. Mirrors internal/replcli's Run(), which already
  /// does the same via startFreshChat(): the old chat is untouched and stays
  /// reachable from the sidebar, this just stops it from being the default.
  /// Skipped on a true first run (no chats at all yet) so it doesn't
  /// interfere with _checkOnboarding's own "chats.isEmpty" launchpad check.
  Future<void> _startFreshChatOnLaunch() async {
    final chats = await ref.read(chatListProvider.future);
    if (chats.isEmpty || !mounted) return;
    final id = await ref.read(chatListProvider.notifier).createNew();
    if (!mounted) return;
    await ref.read(activeChatIdProvider.notifier).switchTo(id);
  }

  /// "/forget …": show what matches, delete only what is chosen, offer undo.
  Future<void> _openForgetDialog(String words) async {
    final api = ref.read(apiClientProvider);
    final messenger = ScaffoldMessenger.of(context);
    final deleted = await showDialog<List<String>>(
      context: context,
      builder: (_) => ForgetDialog(
        words: words,
        chatId: ref.read(activeChatIdProvider).valueOrNull,
      ),
    );
    if (deleted == null || deleted.isEmpty) return;
    messenger.showSnackBar(
      SnackBar(
        content: Text(
          L10n.t('memory_deleted_success', {'n': '${deleted.length}'}),
        ),
        behavior: SnackBarBehavior.floating,
        action: SnackBarAction(
          label: L10n.t('memory_restore_btn'),
          onPressed: () async {
            try {
              final n = await api.restoreMemories(deleted);
              messenger.showSnackBar(
                SnackBar(
                  content: Text(L10n.t('memory_restored_success', {'n': '$n'})),
                ),
              );
            } catch (e) {
              messenger.showSnackBar(
                SnackBar(
                  content: Text(
                    '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}',
                  ),
                ),
              );
            }
          },
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    StartupTiming.instance.mark('first_shell_build');
    final locale = ref.watch(localeProvider);
    L10n.setLocale(locale);
    // Below this width NavRail hides entirely (it never got a mobile
    // breakpoint of its own — confirmed live to permanently eat ~19% of a
    // 375px screen, labels truncating) in favor of a single hamburger
    // opening _buildMobileNavDrawer(), reached from each screen's own menu
    // button via the ancestor Scaffold this build() returns below.
    final narrow = MediaQuery.sizeOf(context).width < MemoTheme.mobileNavBreakpoint;

    // Global error toast: any provider can report a user-facing error here and
    // it will be shown regardless of which screen is currently active.
    ref.listen<String>(errorMessageProvider, (previous, next) {
      if (next.isNotEmpty && mounted) {
        // Above the Settings window when that is open, not behind it.
        TopMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(next),
            backgroundColor: MemoTheme.red,
            behavior: SnackBarBehavior.floating,
          ),
        );
        ref.read(errorMessageProvider.notifier).state = '';
      }
    });

    ref.listen<String?>(forgetRequestProvider, (_, words) {
      if (words == null || !mounted) return;
      ref.read(forgetRequestProvider.notifier).state = null;
      _openForgetDialog(words);
    });

    ref.listen<AsyncValue<AgentEvent>>(agentEventStreamProvider, (prev, next) {
      if (next.hasValue && next.value != null && mounted) {
        final event = next.value!;
        if (event.type == 'permission_request') {
          final waiting = ref.read(waitingPermissionsProvider.notifier);
          waiting.state++;
          unawaited(NotificationService.showPermissionWaiting(
            ToolNames.displayName(event.toolName),
          ));
          unawaited(showDialog<void>(
            context: context,
            barrierDismissible: false,
            builder: (context) => PopScope(
              canPop: false,
              child: PermissionDialog(event: event),
            ),
          ).whenComplete(() {
            unawaited(NotificationService.cancelPermissionWaiting());
            if (waiting.mounted) waiting.state--;
          }));
        }
      }
    });

    ref.listen<int>(commandPaletteRequestProvider, (_, _) => _openPalette());

    ref.listen(setupCompleteProvider, (prev, next) {
      if (prev == true && next == false) {
        setState(() {
          _showLaunchpad = false;
          _showTour = false;
        });
      } else if (prev == false && next == true) {
        WidgetsBinding.instance.addPostFrameCallback((_) => _afterSetup());
      }
    });

    ref.listen(launchpadSeenProvider, (prev, next) {
      if (prev == true && next == false) {
        WidgetsBinding.instance.addPostFrameCallback((_) => _checkOnboarding());
      }
    });

    ref.listen(tourSeenProvider, (prev, next) {
      if (prev == true && next == false) {
        WidgetsBinding.instance.addPostFrameCallback((_) => _checkOnboarding());
      }
    });

    ref.listen(connectionStatusProvider, (prev, next) {
      next.whenData((connected) {
        if (connected) {
          if (!_hasEverConnectedToBackend) {
            unawaited(ref.read(localeProvider.notifier).shareChoiceWithBackend());
          }
          _hasEverConnectedToBackend = true;
          _consecutiveBackendFailures = 0;
        } else if (_hasEverConnectedToBackend) {
          _consecutiveBackendFailures++;
          // The system starts its Memo again, and the page that covers the app
          // meanwhile offers to do it now.
          if (partOfSystem) return;
          if (_consecutiveBackendFailures >= 3 && !_backendDeadDialogShown && mounted) {
            _backendDeadDialogShown = true;
            WidgetsBinding.instance.addPostFrameCallback((_) {
              if (mounted) _showBackendDeadDialog();
            });
          }
        }
      });
    });

    // BUG-ONB6: every one-shot AsyncNotifier below mounts a safe empty/
    // default value instead of erroring while the auth gate is blocked
    // (see each one's own comment, and chat_screen.dart's identical
    // listener for messagesProvider/chatListProvider/activeChatIdProvider,
    // the first three this bug was found on) — but a Notifier's build()
    // can't reliably ref.watch a StreamProvider itself (Riverpod leaves the
    // future pending forever), so something always-mounted has to trigger
    // the reload once the gate actually opens. AppShell is that: the one
    // widget alive for the entire app session regardless of which tab is
    // active, so this single listener covers every settings/agent/skill/
    // model/task-list/provider/orchestra/swarm screen at once instead of
    // each needing its own copy of this listener.
    ref.listen<AsyncValue<AuthGateInfo>>(authGateProvider, (prev, next) {
      if (authGateBlocked(prev?.valueOrNull) != authGateBlocked(next.valueOrNull)) {
        // Remote web origins and phones can initially receive 401 before
        // sign-in. Their local onboarding preference is only a guess; drop
        // its confirmation and read the authenticated server again.
        if (isMobilePlatform || kIsWeb) {
          ref.invalidate(onboardingCheckedProvider);
          ref.invalidate(setupCompleteProvider);
        }
        ref.invalidate(llamaSettingsProvider);
        ref.invalidate(systemPromptProvider);
        ref.invalidate(memorySettingsProvider);
        ref.invalidate(usageStatsProvider);
        ref.invalidate(devGatewayConfigProvider);
        ref.invalidate(memoryEnabledProvider);
        ref.invalidate(browserInstalledProvider);
        ref.invalidate(browserKeepAliveProvider);
        ref.invalidate(whisperEnabledProvider);
        ref.invalidate(speechProviderEnabledProvider);
        ref.invalidate(minimalModeProvider);
        ref.invalidate(minimalModeOverridesProvider);
        ref.invalidate(agentPermissionsProvider);
        ref.invalidate(skillListProvider);
        ref.invalidate(localModelsProvider);
        ref.invalidate(taskListsProvider);
        ref.invalidate(runningTasksProvider);
        ref.invalidate(providerListProvider);
        ref.invalidate(imageConfigProvider);
        ref.invalidate(activeProviderTypeProvider);
        ref.invalidate(orchestraConfigProvider);
        ref.invalidate(swarmStatusProvider);
        // BUG-ONB11: plain FutureProviders behind an IndexedStack screen.
        // They have no retry loop of their own, so this listener is the
        // only thing that ever refetches them. gpuInfoProvider is also
        // invalidated from auth_gate_overlay's login paths (BUG-ONB5);
        // doing it here too costs nothing and covers the gate transitions
        // those five call sites don't know about.
        ref.invalidate(gatewayModelsProvider);
        // The update prompt reads once at start; before the gate opened it got
        // the safe default (nothing to offer), so it asks again now.
        ref.invalidate(updateInfoProvider);
        ref.invalidate(gpuInfoProvider);
        // Drives whether the Swarm tab is shown at all — a stale answer
        // here silently hands that decision to the local mirror pref.
        ref.invalidate(remoteAccessProvider);
        ref.invalidate(whatsAppSelfChatAssistantProvider);
        ref.invalidate(messageReadingProvider);
        // The poll skipped its first turn while the gate was closed; without this
        // Memo looks as if it were running for 20 seconds although it is paused.
        ref.invalidate(pausePollProvider);
        // BUG-ONB13: Live Mode providers were missing from the invalidation list.
        // When the app starts, auth gate is briefly blocked (even on localhost),
        // these providers run, return default config (enabled=false, local engine),
        // auth gate opens, but they were never invalidated — so UI never sees
        // the real backend config (e.g. google_live with API key).
        ref.invalidate(liveModeConfigProvider);
        ref.invalidate(liveModeEnginesProvider);
        // Same shape as BUG-ONB13: both are StateNotifiers that GET their
        // value from the backend exactly once at construction. If that GET
        // ran while the gate was up it 401'd and left them stuck at the
        // false default, so the chat toolbar showed agent mode / web search
        // off even when the backend had them on — and, worse, after the
        // backend persisted agent mode (config.AgentModeConfig) a client
        // that started before the gate opened kept showing it off forever.
        // Invalidating recreates the notifier and re-runs its init GET.
        ref.invalidate(agentEnabledProvider);
        ref.invalidate(onDemandToolsProvider);
        ref.invalidate(webSearchModeProvider);
        // Same shape as agentEnabledProvider/webSearchModeProvider just
        // above (a StateNotifier that GETs its value once at construction,
        // catches a 401 into a debugPrint and stays at its `false`
        // default) but missing from this list — a GET that landed while
        // the gate was still up left incognito/auto-permission showing
        // "off" forever even once the backend reported the real value, no
        // way to recover short of reloading the whole app (O8).
        ref.invalidate(incognitoProvider);
        ref.invalidate(agentAutoPermissionProvider);
        // ClaudeCodeCLIConnectedNotifier/subscriptionsProvider/
        // DreamSettingsNotifier are all already
        // correctly gated in their
        // own build() (authGateBlocked -> safe default, same as every
        // other AsyncNotifier in this list) but were never invalidated
        // here, so a build() landing during the gate window stayed on
        // that safe default for the rest of the session once the gate
        // opened for real (O9) — lower-risk than O8 since these back
        // lazily-mounted Developer/Settings screens rather than
        // always-visible chat UI, but the same class of bug.
        ref.invalidate(claudeCodeCLIConnectedProvider);
        ref.invalidate(subscriptionsProvider);
        ref.invalidate(dreamSettingsProvider);
        // Same shape, lowest risk of the three (autoDispose + only mounted
        // while the Task Loop settings tab is actually open) — added for
        // consistency with the rest of this list.
        ref.invalidate(taskLoopSettingsProvider);
        // BUG-SCAN8: the per-chat Code Mode toggle's FutureProvider.family
        // is built by the always-mounted _AgentTopBar; a 401 during startup
        // stuck it at the "off" default. Invalidate every family instance.
        ref.invalidate(chatCodeModeProvider);
        // Same guard, same reason, for the per-chat sub-mode indicator.
        ref.invalidate(chatCodeSubModeProvider);
        // v4.6.0 Faz D: the task-event SSE also 401s while the gate is up;
        // its own 3s retry loop would eventually recover, this just makes it
        // immediate.
        ref.read(chatTasksProvider.notifier).reconnectNow();
        // learningSettingsProvider had no authGateBlocked guard at all
        // (every sibling StateNotifier in this list does) and is watched
        // from Setup Wizard Step 4 — one of the very screens the original
        // auth-gate-race bug class was discovered on. learningPatternsProvider
        // is the same shape (a plain FutureProvider with no retry of its
        // own). Both now degrade safely in their own build()/guard; this
        // invalidation is what actually recovers them once the gate opens.
        ref.invalidate(learningSettingsProvider);
        ref.invalidate(learningPatternsProvider);
        ref.invalidate(mailAccountsProvider);
        ref.invalidate(mailStatsProvider);
        ref.invalidate(dataNoticesProvider);
        // Another account may be signed in now: a page it may not open goes,
        // with everything the account before saw there.
        setState(() => _visitedTabs.removeWhere((tab) => !_mayOpen(tab)));
        if (!_mayOpen(_currentIndex)) _handleTabChange(0);
        // So does the browser of the agent next to the chat, with its picture.
        if (!readMyPermissions(ref.read(prefsProvider)).agent) {
          ref.invalidate(browserSessionActiveProvider);
          ref.invalidate(browserCurrentUrlProvider);
          ref.invalidate(browserFrameProvider);
        }
      }
    });

    // Keep the per-chat task-event stream alive for the whole app session so
    // the inline task card in chat can render without a screen owning it.
    ref.watch(chatTasksProvider);

    // The tabs are an IndexedStack, not Navigator routes, so Android's system
    // back gesture has nothing to pop and would exit the app from any tab —
    // the single most obviously-broken-feeling thing about a phone build.
    // Handle the two things back should mean here (close the drawer, then
    // return to chat) and only let it exit from chat itself with nothing open.
    return McpApprovalWatcher(
      // MCP calls from the actions group that wait for the user's answer.
      child: PopScope(
      canPop: !isMobilePlatform,
      onPopInvokedWithResult: (didPop, _) {
        if (didPop || !isMobilePlatform) return;
        final scaffold = _scaffoldKey.currentState;
        if (scaffold?.isDrawerOpen ?? false) {
          scaffold!.closeDrawer();
          return;
        }
        if (ref.read(activeTabProvider) != 0) {
          _handleTabChange(0);
          return;
        }
        // Nothing left to go back to: hand the gesture to the OS, which is
        // what canPop:false otherwise suppresses.
        SystemNavigator.pop();
      },
          child: Scaffold(
            key: _scaffoldKey,
            backgroundColor: MemoTheme.of(context).bgApp,
            drawer: narrow ? _buildMobileNavDrawer() : null,
            body: Stack(
              children: [
                // Glass Light paints a soft gradient behind everything so the
                // frosted surfaces have something to diffuse. Dark themes have no
                // gradient and fall through to the solid scaffold background.
                if (MemoTheme.of(context).backgroundGradient != null)
                  Positioned.fill(
                    child: DecoratedBox(
                      decoration: BoxDecoration(
                        gradient: MemoTheme.of(context).backgroundGradient,
                      ),
                    ),
                  ),
                // Keeps every screen's content — top bars, the composer's
                // bottom edge, the NavRail in landscape — clear of the status
                // bar / display cutout / home indicator on mobile and mobile
                // web. Every inset is 0 on desktop, so it is a no-op there.
                // The background gradient above is a separate Stack child and
                // still paints edge-to-edge behind the inset content.
                SafeArea(
                  child: Row(
                  children: [
                    if (!narrow) _buildNavRail(),
                    Expanded(
                      child: Column(
                        children: [
                          Expanded(
                            child: IndexedStack(
                              index: _currentIndex,
                              children: List<Widget>.generate(
                                8,
                                (i) => _buildTabChild(i, locale),
                              ),
                            ),
                          ),
                          const PauseStrip(),
                          // Hidden on mobile — the model/memory status strip
                          // reads as clutter at phone width and its info is
                          // secondary to the actual conversation there.
                          if (!narrow)
                            EngineStrip(
                              onOpenModels: _mayOpen(2) ? () => _handleTabChange(2) : null,
                            ),
                        ],
                      ),
                    ),
                  ],
                  ),
                ),
                // One floating hamburger, present on every screen regardless
                // of whether that screen has its own header — Developer/
                // Models/Calendar/Routines/Swarm never had a menu
                // button of their own (only Chat/Agent did, for their own
                // sidebars), so without this a mobile user navigating there
                // from _buildMobileNavDrawer had no way back. Replaces the
                // per-screen menu buttons Chat/Agent used to render.
                if (narrow) _buildMobileNavButton(),
                if (notificationsSupported) const CalendarReminderBridge(),
                SetupWizardOverlay(),
                if (_showLaunchpad) _buildLaunchpadOverlay(),
                if (_showTour) _buildTourOverlay(),
                LlamaInstallerOverlay(),
                const DataNoticeCard(),
                const BackendUnreachableOverlay(),
                const AuthGateOverlay(),
                const UpdatePrompt(),
                NoticeStack(
                  children: [
                    if (!notificationsSupported)
                      ReminderCard(onOpenCalendar: () => _handleTabChange(calendarTabIndex)),
                    const CalendarNoticeCard(),
                    const TwinReminderCard(),
                    RoutineNoticeCard(onOpenRoutines: () => _handleTabChange(routinesTabIndex)),
                  ],
                ),
                const VersionBanner(),
                ProactiveSuggestionBanner(onOpenChat: () => _handleTabChange(0)),
                const MessageReadingNotice(),
                // Phone-only first screen; renders nothing on desktop/web and
                // once an address has been saved. Last so it covers everything.
                const MobileConnectOverlay(),
              ],
            ),
          ),
    ));
  }

  void _showBackendDeadDialog() {
    showDialog(
      context: context,
      barrierDismissible: false,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('backend_dead_title')),
        content: Text(L10n.t('backend_dead_body')),
        actions: [
          // A backend can go dead because a custom Remote Access URL
          // (Settings) points at a server that's since been shut down —
          // "restart the app" alone doesn't help there, it just reloads the
          // same dead URL. Open the offline address editor directly so the user
          // can reconnect without entering settings or quitting.
          TextButton(
            onPressed: () {
              Navigator.of(ctx).pop();
              showDialog(
                context: context,
                builder: (context) => const ChangeServerDialog(),
              );
            },
            child: Text(L10n.t('backend_unreachable_change_server')),
          ),
          TextButton(
            onPressed: restartApp,
            child: Text(L10n.t('ok')),
          ),
        ],
      ),
    );
  }

  void _afterSetup() {
    if (!mounted) return;
    final chat = takeChatAtStart();
    if (chat.isNotEmpty) {
      unawaited(_openChat(chat));
      return;
    }
    final next = ref.read(afterSetupProvider);
    ref.read(afterSetupProvider.notifier).state = AfterSetup.launchpad;
    switch (next) {
      case AfterSetup.launchpad:
        _checkOnboarding();
      case AfterSetup.chat:
        ref.read(launchpadSeenProvider.notifier).markSeen();
        _openNewChat();
      case AfterSetup.agents:
        ref.read(launchpadSeenProvider.notifier).markSeen();
        _handleTabChange(5);
    }
  }

  /// An empty chat with the cursor in it, null when the backend refuses one. The
  /// tour waits for the next start: it must not cover the first message.
  Future<String?> _openNewChat() async {
    _handleTabChange(0);
    try {
      final id = await ref.read(chatListProvider.notifier).createNew();
      if (!mounted) return null;
      await ref.read(activeChatIdProvider.notifier).switchTo(id);
      if (!mounted) return null;
      ref.read(composerFocusRequestProvider.notifier).state++;
      return id;
    } catch (e) {
      debugPrint('app_shell: could not open a new chat: $e');
      return null;
    }
  }

  void _checkOnboarding() {
    if (!ref.read(setupCompleteProvider)) return;

    final launchpadSeen = ref.read(launchpadSeenProvider);
    final tourSeen = ref.read(tourSeenProvider);

    if (!launchpadSeen) {
      final forceShow = ref.read(launchpadSeenProvider.notifier).forceShow;
      if (forceShow) {
        setState(() => _showLaunchpad = true);
        return;
      }
      final chatsAsync = ref.read(chatListProvider);
      chatsAsync.whenData((chats) {
        if (chats.isEmpty && mounted) {
          setState(() => _showLaunchpad = true);
        } else {
          ref.read(launchpadSeenProvider.notifier).markSeen();
          if (!tourSeen && mounted) setState(() => _showTour = true);
        }
      });
    } else if (!tourSeen) {
      if (mounted) setState(() => _showTour = true);
    }
  }

  Widget _buildNavRail() {
    final c = MemoTheme.of(context);
    final design = MemoTheme.design;
    final floating = c.floating;
    // Incognito is a single global backend flag (internal/app/chat.go),
    // not scoped to the chat screen — but its only visible cue used to be
    // the chat screen's own red background/pill, invisible from every
    // other tab. A user who switched to Settings/Model Store/Calendar
    // while it was on had no way to notice it was still on. This dot on
    // the logo (always present in the rail, regardless of active tab) is
    // the app-wide equivalent.
    final isIncognito = ref.watch(incognitoProvider);
    return Padding(
      // Floating designs lift the rail off the window edge as a rounded card;
      // the others keep it flush against the edge.
      padding: floating
          ? const EdgeInsets.fromLTRB(12, 12, 8, 12)
          : EdgeInsets.zero,
      child: SizedBox(
        width: c.isGlass ? 64 : design.railWidth,
          child: GlassSurface(
            // The page design has no panels: everything sits on one sheet.
            color: design.messages == MessageLayout.page ? c.bgApp : null,
            borderRadius: floating
                ? BorderRadius.circular(MemoTheme.radiusLg)
                : BorderRadius.zero,
            border: design.messages == MessageLayout.page
              ? null
              : floating
              ? Border.all(color: c.borderSoft)
              : Border(right: BorderSide(color: c.borderSoft)),
          shadow: floating ? MemoTheme.shadowLg : null,
          child: Column(
        children: [
          const SizedBox(height: 14),

          // ─── Logo (+ incognito indicator) ─────────────
          _buildLogoWithIncognitoDot(c, isIncognito),

          const SizedBox(height: 20),

          _NavRailButton(
            key: _navKeys[0],
            icon: Icons.chat_bubble_outline,
            activeIcon: Icons.chat_bubble,
            label: L10n.t('chats'),
            isActive: _currentIndex == 0,
            onTap: () => _handleTabChange(0),
          ),

          if (_mayOpen(2))
            _NavRailButton(
              key: _navKeys[2],
              icon: Icons.memory_outlined,
              activeIcon: Icons.memory,
              label: L10n.t('model_store'),
              isActive: _currentIndex == 2,
              onTap: () => _handleTabChange(2),
            ),

          if (_mayOpen(calendarTabIndex))
            _NavRailButton(
              key: _navKeys[3],
              icon: Icons.calendar_month_outlined,
              activeIcon: Icons.calendar_month,
              label: L10n.t('calendar_title'),
              isActive: _currentIndex == calendarTabIndex,
              onTap: () => _handleTabChange(calendarTabIndex),
            ),

          if (_mayOpen(7))
            _NavRailButton(
              key: _navKeys[7],
              icon: Icons.mail_outline,
              activeIcon: Icons.mail,
              label: L10n.t('tab_mail'),
              isActive: _currentIndex == 7,
              onTap: () => _handleTabChange(7),
            ),

          if (_mayOpen(4))
            _NavRailButton(
              key: _navKeys[4],
              icon: Icons.schedule_outlined,
              activeIcon: Icons.schedule,
              label: L10n.t('routines_title'),
              isActive: _currentIndex == 4,
              onTap: () => _handleTabChange(4),
            ),

          if (_mayOpen(5))
            _NavRailButton(
              key: _navKeys[5],
              icon: Icons.code_outlined,
              activeIcon: Icons.code,
              label: L10n.t('tab_dev_gateway'),
              isActive: _currentIndex == 5,
              onTap: () => _handleTabChange(5),
            ),

          // Swarm: Beta-only, and macOS has no rpc-server binary in the
          // bundled release (PLAN_memo_swarm.md Stage 0 verification).
          if (_showSwarmNav())
            _NavRailButton(
              key: _navKeys[6],
              icon: Icons.hub_outlined,
              activeIcon: Icons.hub,
              label: L10n.t('tab_swarm'),
              isActive: _currentIndex == 6,
              onTap: () => _handleTabChange(6),
            ),

          const Spacer(),

          _NavRailButton(
            icon: Icons.settings_outlined,
            activeIcon: Icons.settings,
            label: L10n.t('settings'),
            isActive: false,
            onTap: () => showDialog(
              context: context,
              builder: (context) => SettingsDialog(),
            ),
          ),

          const SizedBox(height: 12),
        ],
        ),
        ),
      ),
    );
  }

  // Mobile replacement for the always-inline NavRail above: one hamburger
  // (opened from whichever screen's own menu button — Scaffold.of(context)
  // finds this Scaffold's drawer since narrow-mode screens no longer wrap
  // themselves in their own Scaffold) with two tabs. "Sohbetler" reuses the
  // exact same ChatSidebar the desktop Chat tab shows inline — picking or
  // creating a chat there also switches to the Chat tab and closes the
  // drawer, since ChatSidebar only ever sets the globally-shared active
  // chat and has no idea which tab is currently visible. "Menü" is
  // NavRail's own destination list, laid out as a full-width, fully-labeled
  // list instead of 9px icon labels — the thing that actually needed
  // fixing (NavRail was never given a mobile breakpoint at all).
  Widget _buildMobileNavDrawer() {
    final onChatsTab = _currentIndex == 0 || _currentIndex == 1;
    return Drawer(
      width: 300,
      child: SafeArea(
        child: DefaultTabController(
          length: 2,
          initialIndex: onChatsTab ? 0 : 1,
          child: Column(
            children: [
              TabBar(
                labelColor: MemoTheme.accent,
                unselectedLabelColor: MemoTheme.of(context).textDim,
                indicatorColor: MemoTheme.accent,
                tabs: [
                  Tab(text: L10n.t('mobile_nav_chats_tab')),
                  Tab(text: L10n.t('mobile_nav_menu_tab')),
                ],
              ),
              Expanded(
                child: TabBarView(
                  children: [
                    ChatSidebar(
                      onChatSelected: () {
                        _handleTabChange(0);
                        Navigator.of(context).pop();
                      },
                    ),
                    _buildMobileNavMenu(),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// The phone's way to every page. It lies on top of the page, which leaves
  /// [MemoTheme.menuInset] free for it; on a chat it is centred in the top bar.
  Widget _buildMobileNavButton() {
    final c = MemoTheme.of(context);
    const size = 40;
    final onChat = _currentIndex == 0;
    final inCard = onChat && c.floating;
    return Positioned(
      top: onChat
          ? (inCard ? 12 : 0) + (MemoTheme.topBarHeight - size) / 2
          : 10,
      left: inCard ? 18 : 8,
      child: SafeArea(
        bottom: false,
        child: Material(
          color: c.bgPanel,
          shape: const CircleBorder(),
          elevation: 2,
          child: InkWell(
            customBorder: const CircleBorder(),
            onTap: () => _scaffoldKey.currentState?.openDrawer(),
            child: Padding(
              padding: const EdgeInsets.all(10),
              child: Icon(Icons.menu, size: 20, color: c.textMain),
            ),
          ),
        ),
      ),
    );
  }

  void _selectMobileTab(int index) {
    _handleTabChange(index);
    Navigator.of(context).pop();
  }

  Widget _buildMobileNavMenu() {
    final c = MemoTheme.of(context);

    Widget item({
      required IconData icon,
      required IconData activeIcon,
      required String label,
      required bool isActive,
      required VoidCallback onTap,
    }) {
      return ListTile(
        leading: Icon(isActive ? activeIcon : icon, color: isActive ? MemoTheme.accent : c.textDim),
        title: Text(
          label,
          style: TextStyle(
            color: isActive ? MemoTheme.accent : c.textMain,
            fontWeight: isActive ? FontWeight.w600 : FontWeight.w400,
          ),
        ),
        selected: isActive,
        selectedTileColor: MemoTheme.accentMuted,
        onTap: onTap,
      );
    }

    return ListView(
      padding: const EdgeInsets.symmetric(vertical: 8),
      children: [
        item(
          icon: Icons.search_rounded,
          activeIcon: Icons.search_rounded,
          label: L10n.t('palette_title'),
          isActive: false,
          onTap: () {
            Navigator.of(context).pop();
            _openPalette();
          },
        ),
        item(
          icon: Icons.chat_bubble_outline,
          activeIcon: Icons.chat_bubble,
          label: L10n.t('chats'),
          isActive: _currentIndex == 0,
          onTap: () => _selectMobileTab(0),
        ),
        if (_mayOpen(2))
          item(
            icon: Icons.memory_outlined,
            activeIcon: Icons.memory,
            label: L10n.t('model_store'),
            isActive: _currentIndex == 2,
            onTap: () => _selectMobileTab(2),
          ),
        if (_mayOpen(calendarTabIndex))
          item(
            icon: Icons.calendar_month_outlined,
            activeIcon: Icons.calendar_month,
            label: L10n.t('calendar_title'),
            isActive: _currentIndex == calendarTabIndex,
            onTap: () => _selectMobileTab(calendarTabIndex),
          ),
        if (_mayOpen(7))
          item(
            icon: Icons.mail_outline,
            activeIcon: Icons.mail,
            label: L10n.t('tab_mail'),
            isActive: _currentIndex == 7,
            onTap: () => _selectMobileTab(7),
          ),
        if (_mayOpen(4))
          item(
            icon: Icons.schedule_outlined,
            activeIcon: Icons.schedule,
            label: L10n.t('routines_title'),
            isActive: _currentIndex == 4,
            onTap: () => _selectMobileTab(4),
          ),
        if (_mayOpen(5))
          item(
            icon: Icons.code_outlined,
            activeIcon: Icons.code,
            label: L10n.t('tab_dev_gateway'),
            isActive: _currentIndex == 5,
            onTap: () => _selectMobileTab(5),
          ),
        if (_showSwarmNav())
          item(
            icon: Icons.hub_outlined,
            activeIcon: Icons.hub,
            label: L10n.t('tab_swarm'),
            isActive: _currentIndex == 6,
            onTap: () => _selectMobileTab(6),
          ),
        const Divider(height: 24),
        item(
          icon: Icons.settings_outlined,
          activeIcon: Icons.settings,
          label: L10n.t('settings'),
          isActive: false,
          onTap: () {
            Navigator.of(context).pop();
            showDialog(context: context, builder: (context) => SettingsDialog());
          },
        ),
      ],
    );
  }

  // Small red dot pinned to the logo's corner when incognito is on — see
  // _buildNavRail's isIncognito comment for why this lives on the always-
  // visible logo rather than only on the chat screen.
  Widget _buildLogoWithIncognitoDot(ThemeColors c, bool isIncognito) {
    final logo = Stack(
      clipBehavior: Clip.none,
      children: [
        const MemoMascotLogo(),
        if (isIncognito)
          Positioned(
            right: -2,
            top: -2,
            child: Container(
              width: 12,
              height: 12,
              decoration: BoxDecoration(
                color: MemoTheme.red,
                shape: BoxShape.circle,
                border: Border.all(color: c.bgPanel, width: 2),
              ),
            ),
          ),
      ],
    );
    if (!isIncognito) return logo;
    return Tooltip(message: L10n.t('incognito_mode'), child: logo);
  }

  Widget _buildLaunchpadOverlay() {
    return Positioned.fill(
      child: Material(
        color: MemoTheme.of(context).bgApp,
        child: LaunchpadView(
          whatsAppConnected: _isWhatsAppConnected(),
          onStartChat: () {
            _closeLaunchpad();
            _openNewChat();
          },
          onNavigateAgent: () async {
            _closeLaunchpad();
            final id = await _openNewChat();
            if (id == null || !mounted) return;
            final chat = (ref.read(chatListProvider).valueOrNull ?? const [])
                .where((c) => c.id == id)
                .firstOrNull;
            if (chat == null) return;
            // The new-chat screen then shows the folder button.
            await setNewChatMode(context, ref, chat, agent: true);
          },
          onNavigateWhatsApp: !readMyPermissions(ref.read(prefsProvider)).whatsapp
              ? null
              : () {
                  _closeLaunchpad();
                  // WhatsApp connection management moved into Settings (see
                  // settings/tabs/whatsapp_tab.dart's doc comment) — no more
                  // dedicated nav tab to jump to.
                  showDialog(
                    context: context,
                    builder: (context) =>
                        SettingsDialog(initialTab: SettingsDialog.whatsAppTabIndex),
                  );
                },
          onNavigateCalendar: !_mayOpen(calendarTabIndex)
              ? null
              : () {
                  _closeLaunchpad();
                  _handleTabChange(calendarTabIndex);
                },
          onSetUpTeam: () {
            _closeLaunchpad();
            showDialog(
              context: context,
              builder: (context) => const OrchestraConfigDialog(),
            );
          },
        ),
      ),
    );
  }

  /// The tour is not started here: it would cover what was just asked for. It
  /// comes at the next start.
  void _closeLaunchpad() {
    ref.read(launchpadSeenProvider.notifier).markSeen();
    setState(() => _showLaunchpad = false);
  }

  Widget _buildTourOverlay() {
    final steps = [
      (0, 'tour_step_chat'),
      (2, 'tour_step_models'),
      (calendarTabIndex, 'tour_step_calendar'),
    ].where((step) => _mayOpen(step.$1));
    return Positioned.fill(
      child: SpotlightTour(
        targetKeys: [for (final (tab, _) in steps) _navKeys[tab]],
        stepTexts: [for (final (_, text) in steps) L10n.t(text)],
        onComplete: () {
          ref.read(tourSeenProvider.notifier).markSeen();
          setState(() => _showTour = false);
        },
        onSkip: () {
          ref.read(tourSeenProvider.notifier).markSeen();
          setState(() => _showTour = false);
        },
      ),
    );
  }

  Widget _buildTabChild(int index, MemoLocale locale) {
    if (!_visitedTabs.contains(index)) {
      return const SizedBox.shrink();
    }
    switch (index) {
      case 0:
        return ChatScreen(key: ValueKey('chat_$locale'));
      // Index 1 used to be the separate Agent screen; keep slot stable.
      case 1:
        return const SizedBox.shrink();
      case 2:
        return ModelStoreScreen(key: ValueKey('models_$locale'));
      case 3:
        return const CalendarScreen();
      case 4:
        return const RoutinesScreen();
      case 5:
        return const DeveloperScreen();
      // Polling is started/stopped in _handleTabChange (KNOWN_ISSUES M04).
      case 6:
        return const SwarmScreen();
      case 7:
        return MailScreen(isActive: _currentIndex == 7);
      default:
        return const SizedBox.shrink();
    }
  }

  void _handleTabChange(int index) {
    if (index == 1) index = 0; // the Agent tab is gone: agent chats live in Chats
    if (!_mayOpen(index)) index = 0;
    setState(() {
      _visitedTabs.add(index);
      _currentIndex = index;
    });
    ref.read(activeTabProvider.notifier).state = index;
    // WhatsApp status polling is no longer driven from here — it moved
    // into Settings > WhatsApp's own init/dispose lifecycle (see
    // settings/tabs/whatsapp_tab.dart) along with the rest of the WhatsApp
    // UI.
    final logsNotifier = ref.read(gatewayLogsProvider.notifier);
    if (index == 5) {
      logsNotifier.startPolling();
    } else {
      logsNotifier.stopPolling();
    }
    // Swarm polling (index 6) — required because IndexedStack keeps every
    // screen mounted forever (KNOWN_ISSUES M04); without start/stop here
    // the swarm tab would poll in the background forever once first opened.
    final swarmNotifier = ref.read(swarmStatusProvider.notifier);
    if (index == 6) {
      swarmNotifier.startPolling();
    } else {
      swarmNotifier.stopPolling();
    }
  }

  bool _mayOpen(int tab) => mayOpenPage(ref.read(prefsProvider), tab);

  bool _isWhatsAppConnected() {
    final statusAsync = ref.read(whatsAppStatusProvider);
    return statusAsync.valueOrNull?.connected ?? false;
  }

  /// Swarm nav is Beta-gated (backend truth via remoteAccessProvider) and
  /// hidden on macOS (no rpc-server binary in the Mac release). dart:io's
  /// Platform throws UnsupportedError the instant any of its getters are
  /// touched on web (confirmed live: this exact line was why the whole
  /// app rendered a blank screen and nothing else on the page ever got a
  /// chance to run — app_shell is the root shell, built immediately after
  /// boot) — kIsWeb must be checked first, every time, never Platform.*
  /// unguarded.
  bool _showSwarmNav() {
    if (!kIsWeb && Platform.isMacOS) return false;
    if (!_mayOpen(6)) return false;
    // See betaEnabledProvider for why the backend's answer wins over the
    // local mirror (a stale local true once kept Swarm visible against a
    // backend with beta:false).
    return ref.watch(betaEnabledProvider);
  }

}

class _NavRailButton extends StatelessWidget {
  final IconData icon;
  final IconData activeIcon;
  final String label;
  final bool isActive;
  final VoidCallback onTap;

  const _NavRailButton({
    super.key,
    required this.icon,
    required this.activeIcon,
    required this.label,
    required this.isActive,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final design = MemoTheme.design;
    // Messenger-style designs fill the active entry; flat ones mark it with a
    // bar on the edge; the rest tint it.
    final filled = design.messages == MessageLayout.messenger;
    final barred = !design.shadows;
    final hue = !isActive
        ? c.textDim
        : filled
            ? c.textInverse
            : MemoTheme.accent;
    final radius = BorderRadius.circular(
      filled ? 999 : (barred ? 0 : MemoTheme.radiusSm),
    );

    final button = InkWell(
      onTap: onTap,
      borderRadius: radius,
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 150),
        width: barred ? double.infinity : (design.railLabels ? 52 : 44),
        height: design.railLabels ? null : (barred ? 40 : 44),
        padding: design.railLabels
            ? const EdgeInsets.symmetric(vertical: 6)
            : EdgeInsets.zero,
        decoration: BoxDecoration(
          color: !isActive || barred
              ? Colors.transparent
              : filled
                  ? MemoTheme.accent
                  : MemoTheme.accentMuted,
          border: barred
              ? Border(
                  left: BorderSide(
                    width: 2,
                    color: isActive ? MemoTheme.accent : Colors.transparent,
                  ),
                )
              : null,
          borderRadius: barred ? null : radius,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          mainAxisAlignment: MainAxisAlignment.center,
          children: [
            Icon(isActive ? activeIcon : icon, size: 20, color: hue),
            if (design.railLabels) ...[
              const SizedBox(height: 2),
              Text(
                label,
                style: TextStyle(
                  fontSize: 9,
                  fontWeight: isActive ? FontWeight.w600 : FontWeight.w400,
                  color: hue,
                ),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
            ],
          ],
        ),
      ),
    );

    return Padding(
      padding: EdgeInsets.only(bottom: barred ? 0 : 4),
      child: Semantics(
        button: true,
        selected: isActive,
        // Without the text under the icon the name moves into a tooltip. With
        // it, the tooltip still helps: long names are cut off at this width.
        child: Tooltip(message: label, child: button),
      ),
    );
  }
}
