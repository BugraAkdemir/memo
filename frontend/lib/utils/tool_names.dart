import 'package:flutter/material.dart';

import '../core/l10n.dart';

class ToolNames {
  /// Tool id → (name key, description key, icon).
  static final Map<String, _ToolMeta> _tools = {
    'read_file': _ToolMeta('tool_read_file', 'tool_read_file_desc', Icons.description_outlined),
    'write_file': _ToolMeta('tool_write_file', 'tool_write_file_desc', Icons.edit_note),
    'delete_file': _ToolMeta('tool_delete_file', 'tool_delete_file_desc', Icons.delete_outline),
    'list_directory': _ToolMeta('tool_list_directory', 'tool_list_directory_desc', Icons.folder_outlined),
    'run_command': _ToolMeta('tool_run_command', 'tool_run_command_desc', Icons.terminal),
    'search_files': _ToolMeta('tool_search_files', 'tool_search_files_desc', Icons.search),
    'get_file_info': _ToolMeta('tool_get_file_info', 'tool_get_file_info_desc', Icons.info_outline),
    'read_env': _ToolMeta('tool_read_env', 'tool_read_env_desc', Icons.settings),
    'edit_file': _ToolMeta('tool_edit_file', 'tool_edit_file_desc', Icons.edit),
    'insert_line': _ToolMeta('tool_insert_line', 'tool_insert_line_desc', Icons.space_bar),
    'delete_lines': _ToolMeta('tool_delete_lines', 'tool_delete_lines_desc', Icons.remove_circle_outline),
    'twin_contacts': _ToolMeta('tool_twin_contacts', 'tool_twin_contacts_desc', Icons.people_outline),
    'contact_timeline': _ToolMeta('tool_contact_timeline', 'tool_contact_timeline_desc', Icons.people_outline),
    'check_availability': _ToolMeta('tool_check_availability', 'tool_check_availability_desc', Icons.people_outline),
    'git_project_status': _ToolMeta('tool_git_project_status', 'tool_git_project_status_desc', Icons.people_outline),
    'twin_commitments': _ToolMeta('tool_twin_commitments', 'tool_twin_commitments_desc', Icons.assignment_turned_in_outlined),
    'twin_pending_actions': _ToolMeta('tool_twin_pending_actions', 'tool_twin_pending_actions_desc', Icons.drafts_outlined),
    'dev_status': _ToolMeta('tool_dev_status', 'tool_dev_status_desc', Icons.code_outlined),
    'mail_accounts': _ToolMeta('tool_mail_accounts', 'tool_mail_accounts_desc', Icons.account_circle_outlined),
    'mail_inbox': _ToolMeta('tool_mail_inbox', 'tool_mail_inbox_desc', Icons.inbox_outlined),
    'mail_search': _ToolMeta('tool_mail_search', 'tool_mail_search_desc', Icons.search),
    'mail_read': _ToolMeta('tool_mail_read', 'tool_mail_read_desc', Icons.mark_email_read_outlined),
    'mail_download_attachment': _ToolMeta('tool_mail_download_attachment', 'tool_mail_download_attachment_desc', Icons.attach_file_outlined),
    'mail_send': _ToolMeta('tool_mail_send', 'tool_mail_send_desc', Icons.send),
    'mail_save_draft': _ToolMeta('tool_mail_save_draft', 'tool_mail_save_draft_desc', Icons.drafts_outlined),
    'telegram_send': _ToolMeta('tool_telegram_send', 'tool_telegram_send_desc', Icons.send),
    'whatsapp_send': _ToolMeta('tool_whatsapp_send', 'tool_whatsapp_send_desc', Icons.send),
    'whatsapp_search': _ToolMeta('tool_whatsapp_search', 'tool_whatsapp_search_desc', Icons.chat),
    'whatsapp_latest': _ToolMeta('tool_whatsapp_latest', 'tool_whatsapp_latest_desc', Icons.chat_bubble_outline),
    'whatsapp_messages': _ToolMeta('tool_whatsapp_messages', 'tool_whatsapp_messages_desc', Icons.history),
    'open_app': _ToolMeta('tool_open_app', 'tool_open_app_desc', Icons.open_in_new),
    'browser_navigate': _ToolMeta('tool_browser_navigate', 'tool_browser_navigate_desc', Icons.public),
    'browser_click': _ToolMeta('tool_browser_click', 'tool_browser_click_desc', Icons.touch_app_outlined),
    'browser_type': _ToolMeta('tool_browser_type', 'tool_browser_type_desc', Icons.keyboard_alt_outlined),
    'browser_scroll': _ToolMeta('tool_browser_scroll', 'tool_browser_scroll_desc', Icons.swap_vert),
    'browser_screenshot': _ToolMeta('tool_browser_screenshot', 'tool_browser_screenshot_desc', Icons.photo_camera_outlined),
    'browser_get_text': _ToolMeta('tool_browser_get_text', 'tool_browser_get_text_desc', Icons.article_outlined),
    'browser_close': _ToolMeta('tool_browser_close', 'tool_browser_close_desc', Icons.close),
    'change_directory': _ToolMeta('tool_change_directory', 'tool_change_directory_desc', Icons.drive_file_move_outline),
    'search_content': _ToolMeta('tool_search_content', 'tool_search_content_desc', Icons.manage_search),
    'run_command_readonly': _ToolMeta('tool_run_command_readonly', 'tool_run_command_readonly_desc', Icons.terminal),
    'web_search': _ToolMeta('tool_web_search', 'tool_web_search_desc', Icons.travel_explore),
    'fetch_page': _ToolMeta('tool_fetch_page', 'tool_fetch_page_desc', Icons.public),
    'share_file': _ToolMeta('tool_share_file', 'tool_share_file_desc', Icons.ios_share),
    'self_clone': _ToolMeta('tool_self_clone', 'tool_self_clone_desc', Icons.copy_all_outlined),
    'configure_provider': _ToolMeta('tool_configure_provider', 'tool_configure_provider_desc', Icons.tune),
    'get_calendar_events': _ToolMeta('tool_get_calendar_events', 'tool_get_calendar_events_desc', Icons.calendar_month_outlined),
    'remember_fact': _ToolMeta('tool_remember_fact', 'tool_remember_fact_desc', Icons.bookmark_add_outlined),
    'forget_memory': _ToolMeta('tool_forget_memory', 'tool_forget_memory_desc', Icons.bookmark_remove_outlined),
    'create_routine': _ToolMeta('tool_create_routine', 'tool_create_routine_desc', Icons.event_repeat),
    'list_routines': _ToolMeta('tool_list_routines', 'tool_list_routines_desc', Icons.event_note),
    'cancel_routine': _ToolMeta('tool_cancel_routine', 'tool_cancel_routine_desc', Icons.event_busy),
    'sys_btrfs_snapshot': _ToolMeta('tool_sys_btrfs_snapshot', 'tool_sys_btrfs_snapshot_desc', Icons.restore),
    'sys_systemd_manage': _ToolMeta('tool_sys_systemd_manage', 'tool_sys_systemd_manage_desc', Icons.miscellaneous_services_outlined),
    'sys_package_env': _ToolMeta('tool_sys_package_env', 'tool_sys_package_env_desc', Icons.apps),
    'sys_kde_control': _ToolMeta('tool_sys_kde_control', 'tool_sys_kde_control_desc', Icons.desktop_windows_outlined),
    'sys_gpu_model_orchestrator': _ToolMeta('tool_sys_gpu_model_orchestrator', 'tool_sys_gpu_model_orchestrator_desc', Icons.memory),
    'sys_network_security': _ToolMeta('tool_sys_network_security', 'tool_sys_network_security_desc', Icons.security_outlined),
  };

  static String displayName(String? toolName) {
    if (toolName == null) return L10n.t('unknown_tool');
    final meta = _tools[toolName];
    if (meta == null) return toolName;
    return L10n.t(meta.nameKey);
  }

  static String description(String? toolName) {
    if (toolName == null) return '';
    final meta = _tools[toolName];
    if (meta == null) return '';
    return L10n.t(meta.descKey);
  }

  static IconData icon(String? toolName) {
    if (toolName == null) return Icons.help_outline;
    return _tools[toolName]?.icon ?? Icons.help_outline;
  }

  static String dangerLabel(String? dangerLevel) {
    switch (dangerLevel) {
      case 'dangerous':
        return L10n.t('danger_dangerous');
      case 'medium':
        return L10n.t('danger_medium');
      case 'safe':
        return L10n.t('danger_safe');
      default:
        return L10n.t('danger_unknown');
    }
  }
}

class _ToolMeta {
  final String nameKey;
  final String descKey;
  final IconData icon;

  const _ToolMeta(this.nameKey, this.descKey, this.icon);
}
