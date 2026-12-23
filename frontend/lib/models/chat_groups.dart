import 'chat.dart';

/// The headings of the chat list, in the order they are shown.
enum ChatGroupKind {
  pinned('chat_group_pinned'),
  today('chat_group_today'),
  yesterday('chat_group_yesterday'),
  lastWeek('chat_group_week'),
  older('chat_group_older');

  const ChatGroupKind(this.labelKey);
  final String labelKey;
}

class ChatGroup {
  final ChatGroupKind kind;
  final List<ChatSession> chats;
  const ChatGroup(this.kind, this.chats);
}

/// How many calendar days ago [updatedAt] ("2026-12-23 14:05") was, or null when
/// it is no date. A clock that is ahead counts as today.
int? _daysAgo(String updatedAt, DateTime now) {
  final at = DateTime.tryParse(updatedAt);
  if (at == null) return null;
  // In UTC, or the day the clocks change would be 23 hours long.
  final days = DateTime.utc(now.year, now.month, now.day)
      .difference(DateTime.utc(at.year, at.month, at.day))
      .inDays;
  return days < 0 ? 0 : days;
}

/// Puts the chats under their headings. Inside a group they keep the order of
/// [chats]; a group without a chat is left out.
List<ChatGroup> groupChats(List<ChatSession> chats, DateTime now) {
  final groups = <ChatGroupKind, List<ChatSession>>{};
  for (final chat in chats) {
    final days = _daysAgo(chat.updatedAt, now);
    final kind = chat.pinned
        ? ChatGroupKind.pinned
        : days == null
            ? ChatGroupKind.older
            : days == 0
                ? ChatGroupKind.today
                : days == 1
                    ? ChatGroupKind.yesterday
                    : days <= 7
                        ? ChatGroupKind.lastWeek
                        : ChatGroupKind.older;
    groups.putIfAbsent(kind, () => []).add(chat);
  }
  return [
    for (final kind in ChatGroupKind.values)
      if (groups[kind] != null) ChatGroup(kind, groups[kind]!),
  ];
}

/// When a chat was last used, as short as its heading allows: the time under
/// "Today" and "Yesterday", the date everywhere else.
String chatDateLabel(ChatSession chat, DateTime now, {ChatGroupKind? under}) {
  final parts = chat.updatedAt.split(' ');
  if (parts.length != 2) return chat.updatedAt;
  final showsTime =
      under == ChatGroupKind.yesterday || _daysAgo(chat.updatedAt, now) == 0;
  return showsTime ? parts[1] : parts[0];
}
