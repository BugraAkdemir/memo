import '../../core/l10n.dart';
import '../../core/platform_capabilities.dart';
import '../../core/search_fold.dart';
import '../../core/system_install.dart';
import '../../core/tray_controller.dart';

/// The pill sections of the General tab, so a search hit can open the right one.
enum GeneralSection { basics, desktop, features, reset, cli }

/// Whether [section] exists in this build. The tray and the mascot need a
/// desktop; a phone has no terminal command to install or remove. A Memo that is
/// part of the system has none of them (see [partOfSystem]).
bool generalSectionAvailable(GeneralSection section) => switch (section) {
      GeneralSection.desktop => trayFeatureSupported && !partOfSystem,
      GeneralSection.cli => !isMobilePlatform && !partOfSystem,
      _ => true,
    };

/// What can be found on a settings page: the names of the settings on it
/// ([labels], L10n keys) and other words people type for them ([keywords], an
/// L10n key whose text is a list separated by commas).
class SettingsTopic {
  final int tab;
  final GeneralSection? section;
  final String keywords;
  final List<String> labels;
  const SettingsTopic(this.tab, this.keywords, this.labels, {this.section});
}

/// The search index. The tab numbers are those of SettingsDialog; every tab
/// needs an entry (settings_search_test.dart).
const settingsTopics = <SettingsTopic>[
  SettingsTopic(0, 'settings_kw_general_basics', ['language', 'streaming', 'pause_title'],
      section: GeneralSection.basics),
  SettingsTopic(0, 'settings_kw_general_desktop',
      ['minimize_to_tray_title', 'mascot_toggle_title', 'mascot_skin_title'],
      section: GeneralSection.desktop),
  SettingsTopic(
      0,
      'settings_kw_general_features',
      [
        'agent_mode_section',
        'web_search_section',
        'memory_section',
        'whisper_section',
        'browser_engine_section',
        'minimal_mode_section',
        'on_demand_tools_section',
      ],
      section: GeneralSection.features),
  SettingsTopic(
      0,
      'settings_kw_general_reset',
      ['settings_reset_setup', 'settings_reset_tour', 'settings_reset_launchpad'],
      section: GeneralSection.reset),
  SettingsTopic(0, 'settings_kw_general_cli',
      ['uninstall_section_title', 'cli_reinstall_title', 'cli_remove_title'],
      section: GeneralSection.cli),
  SettingsTopic(1, 'settings_kw_system_prompt', ['system_prompt_quick_pick_title']),
  SettingsTopic(2, 'settings_kw_incognito_prompt', []),
  SettingsTopic(3, 'settings_kw_memory', [
    'memory_known_facts_title',
    'memory_conversation_title',
    'clear_memory',
    'memory_retrieval_settings',
    'memory_stats_title',
    'memory_learn_title',
    'memory_notes_title',
    'memory_deleted_title',
    'memory_transfer_title',
  ]),
  SettingsTopic(4, 'settings_kw_memory_import', ['memory_import_title']),
  SettingsTopic(5, 'settings_kw_providers',
      ['providers_title', 'add_provider', 'providers_images', 'providers_decisions']),
  SettingsTopic(6, 'settings_kw_cli_connections', []),
  SettingsTopic(7, 'settings_kw_orchestra', ['orchestra_title', 'configure_roles']),
  SettingsTopic(8, 'settings_kw_agent_permissions', []),
  SettingsTopic(9, 'settings_kw_learning', [
    'learning_title',
    'learning_proactive_title',
    'learning_patterns_title',
    'learning_guess_time_title',
  ]),
  SettingsTopic(10, 'settings_kw_mood',
      ['mood_title', 'mood_self_interest_title', 'mood_system_management_title']),
  SettingsTopic(11, 'settings_kw_skills', ['skill_management_btn']),
  SettingsTopic(12, 'settings_kw_gpu', [
    'gpu_section_title',
    'hardware_status',
    'engine_mode',
    'model_params',
    'llama_reinstall',
  ]),
  SettingsTopic(13, 'settings_kw_stats', ['stats_title', 'stats_cache_title']),
  SettingsTopic(14, 'settings_kw_backup', [
    'backup_cloud_title',
    'backup_wipe_title',
    'backup_encryption_passphrase',
    'backup_copies_title',
  ]),
  SettingsTopic(15, 'settings_kw_remote', [
    'remote_auth_section_title',
    'remote_devices_section_title',
    'remote_tailscale_title',
    'remote_backend_url_label',
  ]),
  SettingsTopic(16, 'settings_kw_beta',
      ['beta_item_swarm_title', 'beta_item_open_app_title', 'beta_item_browser_title']),
  SettingsTopic(17, 'settings_kw_about', ['about_license_title', 'about_tech_title']),
  SettingsTopic(18, 'settings_kw_taskloop',
      ['taskloop_settings', 'taskloop_auto_approve', 'taskloop_granularity']),
  SettingsTopic(19, 'settings_kw_report_bug', []),
  SettingsTopic(20, 'settings_kw_accounts',
      ['accounts_add', 'accounts_change_password', 'accounts_sign_out']),
  SettingsTopic(21, 'settings_kw_dream', []),
  SettingsTopic(22, 'settings_kw_whatsapp',
      ['whatsapp_self_chat_assistant_title', 'message_reading_whatsapp_title']),
  SettingsTopic(23, 'settings_kw_telegram', []),
  SettingsTopic(24, 'settings_kw_live_mode',
      ['live_mode_engine_label', 'live_mode_voice_label', 'live_mode_barge_in_label']),
  SettingsTopic(25, 'settings_kw_subscriptions', []),
  SettingsTopic(26, 'settings_kw_code_prompts', []),
  SettingsTopic(27, 'settings_kw_web_chat', []),
  SettingsTopic(28, 'settings_kw_privacy', ['only_here_title', 'privacy_share_usage_title']),
  SettingsTopic(29, 'settings_kw_mail', ['mail_reply_title', 'message_reading_mail_title']),
  SettingsTopic(30, 'settings_kw_appearance', [
    'appearance_design',
    'appearance_palette',
    'appearance_brightness',
    'appearance_text_size',
  ]),
];

/// Why a page is in the result list.
class SettingsHit {
  /// The settings or words that matched, or null when the page's own name did.
  final String? reason;

  /// The section of the General tab the first match is in.
  final GeneralSection? section;
  const SettingsHit({this.reason, this.section});
}

/// Whether the page [tab], shown as [title] and named by the L10n key
/// [titleKey], answers to [query]; null when it does not. Both languages count:
/// a person who follows an English guide types "backup" in a Turkish app.
SettingsHit? searchSettingsTab({
  required int tab,
  required String title,
  required String titleKey,
  required String query,
}) {
  final needle = foldForSearch(query.trim());
  if (needle.isEmpty) return const SettingsHit();
  final byName = foldForSearch(title).contains(needle);

  final reasons = <String>[];
  GeneralSection? section;
  void found(String text, GeneralSection? where) {
    if (reasons.isEmpty) section = where;
    if (reasons.length < 2 && !reasons.contains(text)) reasons.add(text);
  }

  final topics = [
    for (final t in settingsTopics)
      if (t.tab == tab && (t.section == null || generalSectionAvailable(t.section!))) t,
  ];
  for (final topic in topics) {
    for (final key in topic.labels) {
      if (L10n.inAllLanguages(key).any((text) => matchesWordStarts(text, query))) {
        found(L10n.t(key), topic.section);
      }
    }
  }
  // The other words only speak when no setting on the page is named like that.
  if (reasons.isEmpty) {
    for (final topic in topics) {
      for (final list in L10n.inAllLanguages(topic.keywords)) {
        for (final word in list.split(',')) {
          if (matchesWordStarts(word, query)) found(word.trim(), topic.section);
        }
      }
    }
  }
  if (byName) return SettingsHit(section: section);
  if (reasons.isNotEmpty) {
    return SettingsHit(reason: reasons.join(' · '), section: section);
  }
  for (final name in L10n.inAllLanguages(titleKey)) {
    if (foldForSearch(name).contains(needle)) return SettingsHit(reason: name);
  }
  return null;
}
