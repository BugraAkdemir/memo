import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/text_fold.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/models/chat_groups.dart';

ChatSession _chat(String id, String updatedAt, {bool pinned = false}) => ChatSession(
      id: id,
      title: id,
      createdAt: '',
      updatedAt: updatedAt,
      msgCount: 1,
      pinned: pinned,
    );

void main() {
  final now = DateTime(2026, 12, 23, 0, 30);

  test('chats stand under pinned, today, yesterday, last 7 days and older', () {
    final groups = groupChats([
      _chat('ahead', '2026-12-24 09:00'),
      _chat('today', '2026-12-23 00:05'),
      _chat('last night', '2026-12-22 23:59'),
      _chat('a week', '2026-12-16 08:00'),
      _chat('eight days', '2026-12-15 23:00'),
      _chat('no date', ''),
      _chat('kept', '2025-01-01 10:00', pinned: true),
    ], now);
    expect(
      {for (final g in groups) g.kind: [for (final c in g.chats) c.id]},
      {
        ChatGroupKind.pinned: ['kept'],
        ChatGroupKind.today: ['ahead', 'today'],
        ChatGroupKind.yesterday: ['last night'],
        ChatGroupKind.lastWeek: ['a week'],
        ChatGroupKind.older: ['eight days', 'no date'],
      },
    );
    expect(groups.first.kind, ChatGroupKind.pinned);
  });

  test('a group without a chat has no heading', () {
    expect(groupChats([_chat('a', '2026-12-23 00:05')], now).map((g) => g.kind), [ChatGroupKind.today]);
    expect(groupChats(const [], now), isEmpty);
  });

  test('the date is as short as the heading allows', () {
    final yesterday = _chat('a', '2026-12-22 23:59');
    expect(chatDateLabel(_chat('a', '2026-12-23 00:05'), now, under: ChatGroupKind.today), '00:05');
    expect(chatDateLabel(yesterday, now, under: ChatGroupKind.yesterday), '23:59');
    expect(chatDateLabel(yesterday, now, under: ChatGroupKind.pinned), '2026-12-22');
    expect(chatDateLabel(_chat('a', ''), now), '');
  });

  test('a search does not care about capitals and Turkish letters', () {
    expect(foldLetters('ŞİFRE Iğdır'), 'sifre igdir');
    expect(foldLetters('Çok ÖNEMLİ').length, 'Çok ÖNEMLİ'.length);
  });
}
