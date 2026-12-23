// The pictures of the README, drawn from the real app with made-up data, so they can
// be made again after every change instead of growing old:
//
//   flutter test tool/gallery --update-goldens
//
// then copy goldens/readme_*.png to docs/assets/screen/ (the "UI Gallery" workflow
// makes them too).
import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/agent.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/agent_provider.dart';
import 'package:memo_flutter/screens/app_shell.dart';
import 'package:memo_flutter/widgets/settings_dialog.dart';

import 'harness.dart';

final _now = DateTime.now();

String _stamp(int daysAgo, [int hour = 9]) {
  final d = DateTime(_now.year, _now.month, _now.day - daysAgo, hour, 12);
  String two(int n) => '$n'.padLeft(2, '0');
  return '${d.year}-${two(d.month)}-${two(d.day)} ${two(d.hour)}:${two(d.minute)}';
}

Map<String, Object> _chat(String id, String title, int daysAgo, int count, {bool pinned = false, String? project}) => {
      'id': id,
      'title': title,
      'created_at': _stamp(daysAgo),
      'updated_at': _stamp(daysAgo),
      'msg_count': count,
      'pinned': pinned,
      'project_path': ?project,
    };

const _gemma = '/models/gemma-3-12b-it-Q4_K_M.gguf';

/// A computer with a graphics card, a running local model and a few weeks of use.
Map<String, Object> _demo({String? project, List<Map<String, Object>> events = const []}) => {
      '/api/chats': [
        _chat('c1', project == null ? 'Weekend in Lisbon' : 'Wrong total in the cart', 0, 6, project: project),
        _chat('c2', 'Ideas for the kitchen', 0, 14, pinned: true),
        _chat('c3', 'Letter to the landlord', 1, 8),
        _chat('c4', 'Running plan for spring', 1, 21),
        _chat('c5', 'Explain compound interest', 3, 5),
        _chat('c6', 'Birthday present for Elif', 5, 9),
        _chat('c7', 'Backup script', 19, 12),
      ],
      '/api/gpu': {
        'type': 'nvidia',
        'name': 'GeForce RTX 4070',
        'vram_mb': 12282,
        'recommended_layers': 99,
        'ram_total_mb': 32768,
      },
      '/api/models/status': {'running': true, 'model_name': 'gemma-3-12b-it', 'model_path': _gemma, 'port': 8080},
      '/api/models/embedding/status': {
        'running': true,
        'model_name': 'nomic-embed-text-v1.5',
        'model_path': '/models/nomic-embed-text-v1.5.Q8_0.gguf',
      },
      '/api/models/local': [
        _model('google/gemma-3-12b-it-GGUF', 'gemma-3-12b-it-Q4_K_M.gguf', 7300000000, vision: true),
        _model('Qwen/Qwen3-8B-GGUF', 'Qwen3-8B-Q5_K_M.gguf', 5850000000, tools: true),
        _model('microsoft/Phi-4-mini-instruct-GGUF', 'Phi-4-mini-instruct-Q4_K_M.gguf', 2490000000, tools: true),
        _model('nomic-ai/nomic-embed-text-v1.5-GGUF', 'nomic-embed-text-v1.5.Q8_0.gguf', 146000000, embedding: true),
      ],
      '/api/models/files': [
        for (final (quant, size) in const [
          ('Q8_0', 15700000000),
          ('Q6_K', 12120000000),
          ('Q5_K_M', 10510000000),
          ('Q4_K_M', 9000000000),
          ('Q3_K_M', 7320000000),
        ])
          {'filename': 'Qwen3-14B-$quant.gguf', 'size': size},
      ],
      '/api/memory/enabled': {'enabled': true},
      '/api/memory/known-facts': [
        for (final (i, fact) in _facts.indexed)
          {
            'id': 'f$i',
            'content': fact,
            'timestamp': DateTime(_now.year, _now.month, _now.day - i * 4, 10).toUtc().toIso8601String(),
            'source': 'explicit',
            'match_type': 'pinned',
          },
      ],
      '/api/calendar/events': events,
      '/api/calendar/settings': {'reminder_lead_minutes': 30},
    };

const _facts = [
  'Is vegetarian and allergic to walnuts',
  'Works night shifts at the hospital on Mondays',
  'Sister is called Elif; her birthday is on 14 May',
  'Prefers short answers without bullet points',
  'Moved to Lisbon in October',
  'Is learning Portuguese, wants to be corrected',
];

Map<String, Object> _model(String repo, String file, int size,
        {bool vision = false, bool tools = false, bool embedding = false}) =>
    {
      'repo_id': repo,
      'filename': file,
      'path': '/models/$file',
      'size': size,
      'is_embedding': embedding,
      'supports_vision': vision,
      'supports_tools': tools,
      'max_context': 131072,
    };

const _weekend = [
  ChatMessage(role: 'user', content: 'Can you plan my Saturday? My sister is visiting.', timestamp: '14:02'),
  ChatMessage(
    role: 'assistant',
    timestamp: '14:02',
    memoryUsed: 3,
    durationSecs: 4.2,
    content: '''
Nice, Elif is coming! You both sleep in after your night shift, so nothing before eleven:

### Saturday
- **11:00** Brunch at a place with a vegetarian menu, no walnuts in the granola
- **13:30** Tram 28 up to the Castelo, tickets online to skip the queue
- **17:00** Sunset at the Miradouro da Graça

Shall I put the three into your calendar?''',
  ),
  ChatMessage(role: 'user', content: 'Yes please. And keep Sunday free.', timestamp: '14:03'),
  ChatMessage(
    role: 'assistant',
    timestamp: '14:03',
    memoryUsed: 1,
    durationSecs: 1.1,
    content: 'Done: three entries on Saturday, and Sunday stays empty. *Bom fim de semana!*',
  ),
];

const _bug = [
  ChatMessage(
    role: 'user',
    content: 'The cart shows a wrong total when a coupon is used. Find out why and fix it.',
    timestamp: '16:20',
  ),
  ChatMessage(
    role: 'assistant',
    timestamp: '16:21',
    durationSecs: 38,
    agentEvents: [
      {'type': 'narration', 'content': 'I will look at how the total is calculated first.'},
      {'type': 'tool_result', 'tool': 'search_content', 'args': {'pattern': 'coupon', 'path': 'src'}, 'result': 'src/cart/total.ts:14', 'duration_ms': 40},
      {'type': 'tool_result', 'tool': 'read_file', 'args': {'path': 'src/cart/total.ts'}, 'result': '...', 'duration_ms': 6},
      {'type': 'narration', 'content': 'Found it: the coupon is taken off before the shipping costs are added, and then once more at the end.'},
      {'type': 'tool_result', 'tool': 'edit_file', 'args': {'path': 'src/cart/total.ts'}, 'result': 'ok', 'duration_ms': 9},
      {
        'type': 'file_changes',
        'turn_id': 't1',
        'files': [
          {'name': 'src/cart/total.ts', 'action': 'modify', 'added': 4, 'removed': 7},
          {'name': 'test/cart/total.test.ts', 'action': 'create', 'added': 22, 'removed': 0},
        ],
      },
    ],
    content: 'The coupon was subtracted twice. It is now taken off once, after the shipping costs, and a new test covers a cart with a coupon. Let me run the tests to be sure.',
  ),
];

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUpAll(loadGalleryFonts);

  const look = Appearance();

  void shot(
    String name, {
    Appearance appearance = look,
    Brightness brightness = Brightness.dark,
    Map<String, Object>? data,
    List<ChatMessage> messages = _weekend,
    Size size = const Size(1280, 800),
    Future<void> Function(WidgetTester tester, ProviderContainer container)? act,
  }) {
    testWidgets('readme $name', (tester) async {
      await renderShell(
        tester,
        name: 'readme_$name',
        appearance: appearance,
        brightness: brightness,
        data: data ?? _demo(),
        messages: messages,
        locale: MemoLocale.en,
        size: size,
        act: act == null ? null : (container) => act(tester, container),
      );
    }, variant: TargetPlatformVariant.only(TargetPlatform.linux));
  }

  Future<void> openPage(WidgetTester tester, String key) async {
    await tester.tap(find.text(L10n.t(key)).first);
    await tester.pump(const Duration(milliseconds: 300));
  }

  shot('chat');
  for (final (design, brightness) in const [
    (MemoDesign.page, Brightness.light),
    (MemoDesign.soft, Brightness.light),
    (MemoDesign.studio, Brightness.dark),
    (MemoDesign.console, Brightness.dark),
  ]) {
    shot('design_${design.name}', appearance: Appearance(design: design), brightness: brightness);
  }
  shot('memory', act: (tester, _) async {
    unawaited(showDialog<void>(
      context: tester.element(find.byType(AppShell)),
      builder: (_) => const SettingsDialog(initialTab: SettingsDialog.memoryTabIndex),
    ));
  });
  shot('agent', data: _demo(project: '/home/you/webshop'), messages: _bug);
  shot('permission', data: _demo(project: '/home/you/webshop'), messages: _bug, act: (tester, container) async {
    container.read(agentEventBusProvider).emit(const AgentEvent(
      type: 'permission_request',
      requestId: 'r1',
      toolName: 'run_command',
      dangerLevel: 'dangerous',
      args: {'command': 'npm test -- cart'},
      cwd: '/home/you/webshop',
      remember: 'command',
      waitSecs: 900,
    ));
  });
  shot('calendar', data: _demo(events: _events()), act: (tester, _) => openPage(tester, 'calendar_title'));
  shot('models', act: (tester, _) async {
    await openPage(tester, 'model_store');
    await tester.tap(find.text('Qwen 3 14B'));
  });
  shot('my_models', act: (tester, _) async {
    await openPage(tester, 'model_store');
    await openPage(tester, 'tab_my_models');
  });
}

List<Map<String, Object>> _events() {
  Map<String, Object> event(int days, int hour, String title, [String note = '']) => {
        'id': '$days-$hour',
        'title': title,
        'description': note,
        'start_time': DateTime(_now.year, _now.month, _now.day + days, hour).toUtc().toIso8601String(),
      };
  return [
    event(-6, 18, 'Portuguese class'),
    event(-3, 9, 'Dentist'),
    event(0, 17, 'Pick up Elif at the airport', 'You mentioned it in a chat'),
    event(0, 20, 'Dinner at home'),
    event(1, 11, 'Brunch with Elif'),
    event(1, 13, 'Tram 28 and the Castelo'),
    event(4, 18, 'Portuguese class'),
    event(6, 10, 'Call the landlord'),
  ];
}
