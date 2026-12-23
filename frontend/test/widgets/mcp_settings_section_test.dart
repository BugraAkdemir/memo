import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/mcp.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/mcp/mcp_settings_section.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  bool enabled = false;
  final clients = <McpClientInfo>[];
  Map<String, Object>? created;
  Map<String, Object>? updated;

  McpAgents agents = const McpAgents(local: true, agents: []);
  final agentCalls = <String>[];

  /// What connecting an agent answers; null fails.
  McpConnected? connectResult;

  @override
  Future<McpAgents> getMcpAgents() async => agents;

  @override
  Future<McpConnected> connectMcpAgent(String agent) async {
    agentCalls.add('connect $agent');
    final result = connectResult;
    if (result == null) throw Exception('the $agent command was not found');
    clients.add(McpClientInfo(id: '$agent-1', name: agent, groups: const ['web'], memoryScope: 'general'));
    agents = McpAgents(
      local: true,
      agents: [
        for (final a in agents.agents)
          a.agent == agent ? McpAgent(agent: agent, label: a.label, connected: true, clientId: '$agent-1') : a,
      ],
    );
    return result;
  }

  @override
  Future<void> disconnectMcpAgent(String agent) async => agentCalls.add('disconnect $agent');

  @override
  Future<void> updateMcpClient(String id, {required List<String> groups, required String memoryScope}) async {
    updated = {'id': id, 'groups': groups, 'memory': memoryScope};
  }

  @override
  Future<McpStatus> getMcpStatus() async => McpStatus(
    enabled: enabled,
    clients: List.of(clients),
    groups: const ['web', 'memory'],
    url: 'http://127.0.0.1:8090/mcp',
  );

  @override
  Future<void> setMcpEnabled(bool v) async => enabled = v;

  @override
  Future<McpCreatedClient> createMcpClient({
    required String name,
    required List<String> groups,
    required String memoryScope,
  }) async {
    created = {'name': name, 'groups': groups, 'memory': memoryScope};
    final c = McpClientInfo(id: 'c1', name: name, groups: groups, memoryScope: memoryScope);
    clients.add(c);
    return McpCreatedClient(
      client: c,
      token: 'memo-mcp-secret',
      url: 'http://127.0.0.1:8090/mcp',
      snippets: const [McpSnippet(label: 'Zed', file: '/home/u/.config/zed/settings.json', text: '{"context_servers": {}}')],
    );
  }
}

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  Future<_Api> pump(WidgetTester tester, {_Api? given, double width = 1200}) async {
    tester.view.physicalSize = Size(width, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final api = given ?? _Api();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [apiClientProvider.overrideWithValue(api)],
        child: const MaterialApp(
          home: Scaffold(body: SingleChildScrollView(child: McpSettingsSection())),
        ),
      ),
    );
    await tester.pumpAndSettle();
    return api;
  }

  testWidgets('switch turns the server on', (tester) async {
    final api = await pump(tester);
    expect(find.text(L10n.t('mcp_no_clients')), findsOneWidget);
    await tester.tap(find.byType(Switch));
    await tester.pumpAndSettle();
    expect(api.enabled, isTrue);
  });

  testWidgets('add client sends defaults, then shows the token once with setup snippets', (tester) async {
    final api = await pump(tester);
    await tester.tap(find.text(L10n.t('mcp_add_client')));
    await tester.pumpAndSettle();

    // Creating without a name is refused in the dialog.
    await tester.tap(find.text(L10n.t('mcp_create')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('mcp_name_required')), findsOneWidget);
    expect(api.created, isNull);

    await tester.enterText(find.byType(TextField), 'codex');
    await tester.tap(find.text(L10n.t('mcp_create')));
    await tester.pumpAndSettle();

    expect(api.created, {
      'name': 'codex',
      'groups': ['web', 'memory', 'calendar', 'skills'],
      'memory': 'general',
    });
    expect(find.text('memo-mcp-secret'), findsOneWidget);
    // The setup texts are the backend's: only it knows its own path.
    expect(find.text('{"context_servers": {}}'), findsOneWidget);
    expect(find.text('/home/u/.config/zed/settings.json'), findsOneWidget);

    await tester.tap(find.text(L10n.t('mcp_done')));
    await tester.pumpAndSettle();
    expect(find.text('codex'), findsOneWidget);
  });

  testWidgets('the dialog says what is allowed and never creates a client with nothing chosen', (tester) async {
    final api = await pump(tester);
    await tester.tap(find.text(L10n.t('mcp_add_client')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'codex');

    // The preselected scope is what the backend gives, not "none".
    expect(find.text(L10n.t('mcp_reach_general')), findsOneWidget);
    await tester.tap(find.text(L10n.t('mcp_memory_all')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('mcp_reach_all')), findsOneWidget);

    Future<void> untick(String group) async {
      await tester.tap(find.text(L10n.t('mcp_group_${group}_title')));
      await tester.pumpAndSettle();
    }

    await untick('memory');
    expect(find.text(L10n.t('mcp_reach_none')), findsOneWidget);
    expect(find.text(L10n.t('mcp_memory_all')), findsNothing);

    for (final g in ['web', 'calendar', 'skills']) {
      await untick(g);
    }
    expect(find.text(L10n.t('mcp_groups_required')), findsOneWidget);
    await tester.tap(find.text(L10n.t('mcp_create')));
    await tester.pumpAndSettle();
    expect(api.created, isNull);

    await untick('web'); // ticks it again
    await tester.tap(find.text(L10n.t('mcp_create')));
    await tester.pumpAndSettle();
    expect(api.created?['groups'], ['web']);
  });

  testWidgets('the client list says in words what a client can do', (tester) async {
    tester.view.physicalSize = const Size(1200, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final api = _Api()
      ..clients.addAll([
        // An older client: 'none' has meant the general memory for a while.
        McpClientInfo.fromJson(const {
          'id': 'c1',
          'name': 'old',
          'groups': ['memory', 'memory_write'],
          'memory_scope': 'none',
        }),
        McpClientInfo.fromJson(const {
          'id': 'c2',
          'name': 'web-only',
          'groups': ['web'],
        }),
      ]);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [apiClientProvider.overrideWithValue(api)],
        child: const MaterialApp(
          home: Scaffold(body: SingleChildScrollView(child: McpSettingsSection())),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('mcp_reach_general')), findsOneWidget);
    expect(find.text(L10n.t('mcp_reach_none')), findsOneWidget);
    expect(find.textContaining(L10n.t('mcp_group_memory_write_title')), findsNothing);
    expect(find.textContaining(L10n.t('mcp_group_web_desc')), findsOneWidget);
  });

  testWidgets('one press connects an agent that was found', (tester) async {
    final api = _Api()
      ..agents = const McpAgents(local: true, agents: [McpAgent(agent: 'cursor', label: 'Cursor')])
      ..connectResult = const McpConnected(label: 'Cursor');
    await pump(tester, given: api);
    expect(find.text(L10n.t('mcp_agent_not_connected')), findsOneWidget);

    await tester.tap(find.text(L10n.t('mcp_agent_connect')));
    await tester.pumpAndSettle();
    expect(api.agentCalls, ['connect cursor']);
    expect(find.text(L10n.t('mcp_agent_connected', {'name': 'Cursor'})), findsOneWidget);
    expect(find.text(L10n.t('mcp_agent_ok')), findsOneWidget);
    expect(find.text(L10n.t('mcp_used_never')), findsOneWidget);
    // Its client is shown with the agent, not a second time below.
    expect(find.text(L10n.t('mcp_no_clients')), findsOneWidget);

    await tester.tap(find.text(L10n.t('mcp_agent_disconnect')));
    await tester.pumpAndSettle();
    expect(api.agentCalls, ['connect cursor'], reason: 'asks first');
    await tester.tap(find.widgetWithText(FilledButton, L10n.t('mcp_agent_disconnect')));
    await tester.pumpAndSettle();
    expect(api.agentCalls, ['connect cursor', 'disconnect cursor']);
  });

  testWidgets('says why connecting failed, and shows what Memo could not write', (tester) async {
    final api = _Api()
      ..agents = const McpAgents(local: true, agents: [McpAgent(agent: 'zed', label: 'Zed')]);
    await pump(tester, given: api);
    await tester.tap(find.text(L10n.t('mcp_agent_connect')));
    await tester.pumpAndSettle();
    expect(find.textContaining('the zed command was not found'), findsOneWidget);

    api.connectResult = const McpConnected(
      label: 'Zed',
      manual: McpSnippet(label: 'Zed', file: '/home/u/.config/zed/settings.json', text: '{"memo": 1}'),
    );
    await tester.tap(find.text(L10n.t('mcp_agent_connect')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('mcp_manual_body')), findsOneWidget);
    expect(find.text('{"memo": 1}'), findsOneWidget);
  });

  testWidgets('permissions of a connected agent can be changed in place', (tester) async {
    final api = _Api()
      ..clients.add(
        McpClientInfo(
          id: 'c7',
          name: 'claude-code',
          groups: const ['web', 'memory', 'mail'],
          memoryScope: 'all',
          lastUsedAt: DateTime.now().subtract(const Duration(hours: 3, minutes: 5)),
        ),
      )
      ..agents = const McpAgents(
        local: true,
        agents: [McpAgent(agent: 'claude-code', label: 'Claude Code', connected: true, clientId: 'c7', broken: true)],
      );
    // 360 px: a phone. Nothing may overflow there.
    await pump(tester, given: api, width: 360);
    expect(find.text(L10n.t('mcp_agent_broken')), findsOneWidget);
    expect(find.text(L10n.t('mcp_agent_repair')), findsOneWidget);
    expect(find.text(L10n.t('mcp_used_hours', {'n': '3'})), findsOneWidget);

    await tester.tap(find.widgetWithText(OutlinedButton, L10n.t('mcp_edit')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('mcp_edit_title', {'name': 'Claude Code'})), findsOneWidget);
    expect(find.byType(TextField), findsNothing);
    await tester.tap(find.widgetWithText(CheckboxListTile, L10n.t('mcp_group_mail_title')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.updated, {
      'id': 'c7',
      'groups': ['web', 'memory'],
      'memory': 'all',
    });
  });

  // Up to 5.2 writing was a permission of its own. It is not in the list any more,
  // so it has to go together with Memory: nothing else could take it away.
  testWidgets('unticking Memory also takes the old write permission away', (tester) async {
    final api = _Api()
      ..clients.add(
        const McpClientInfo(id: 'c8', name: 'codex', groups: ['web', 'memory', 'memory_write'], memoryScope: 'general'),
      );
    await pump(tester, given: api);
    await tester.tap(find.byTooltip(L10n.t('mcp_edit')));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(CheckboxListTile, L10n.t('mcp_group_memory_title')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('mcp_reach_none')), findsOneWidget);
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.updated?['groups'], ['web']);
  });

  testWidgets('an app on another device says where to connect agents', (tester) async {
    final api = _Api()..agents = const McpAgents(local: false, agents: []);
    await pump(tester, given: api);
    expect(find.text(L10n.t('mcp_agents_elsewhere')), findsOneWidget);
    expect(find.text(L10n.t('mcp_agent_connect')), findsNothing);
  });

  test('last use in words', () {
    final now = DateTime(2026, 12, 23, 12);
    expect(mcpLastUsedInWords(null, now: now), L10n.t('mcp_used_never'));
    expect(mcpLastUsedInWords(now.subtract(const Duration(seconds: 20)), now: now), L10n.t('mcp_used_now'));
    expect(mcpLastUsedInWords(now.subtract(const Duration(minutes: 5)), now: now), L10n.t('mcp_used_minutes', {'n': '5'}));
    expect(mcpLastUsedInWords(now.subtract(const Duration(days: 4)), now: now), L10n.t('mcp_used_days', {'n': '4'}));
  });

  test('reads agents and results, and tolerates missing parts', () {
    final agents = McpAgents.fromJson(const {
      'local': true,
      'agents': [
        {'agent': 'codex', 'label': 'Codex', 'found': true, 'connected': true, 'client_id': 'c1', 'problem': 'gone'},
        'junk',
      ],
    });
    expect(agents.agents.single.broken, isTrue);
    expect(agents.agents.single.clientId, 'c1');
    expect(McpAgents.fromJson(const {}).local, isFalse);
    final done = McpConnected.fromJson(const {
      'label': 'Zed',
      'manual': {'file': '/f', 'snippet': '{}', 'reason': 'comments'},
    });
    expect(done.manual?.text, '{}');
    expect(McpConnected.fromJson(const {'label': 'Zed'}).manual, isNull);
  });

  test('every group the UI offers has both translations', () {
    for (final g in mcpGroupOrder) {
      for (final locale in MemoLocale.values) {
        L10n.setLocale(locale);
        for (final k in ['mcp_group_${g}_title', 'mcp_group_${g}_desc']) {
          expect(L10n.t(k), isNot(k), reason: '$k missing in $locale');
        }
      }
    }
  });
}
