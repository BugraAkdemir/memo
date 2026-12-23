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
    return McpCreatedClient(client: c, token: 'memo-mcp-secret', url: 'http://127.0.0.1:8090/mcp');
  }
}

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  Future<_Api> pump(WidgetTester tester) async {
    tester.view.physicalSize = const Size(1200, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final api = _Api();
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
    // Antigravity only accepts serverUrl for remote servers.
    expect(find.textContaining('"serverUrl": "http://127.0.0.1:8090/mcp"'), findsOneWidget);
    expect(find.textContaining('MEMO_MCP_TOKEN = "memo-mcp-secret"'), findsOneWidget);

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
