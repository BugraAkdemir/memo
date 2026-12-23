import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// A backend that remembers one language; null means it cannot be reached.
class _Api extends MemoApiClient {
  _Api(this.language) : super(baseUrl: 'http://memo.test');
  String? language;
  final List<String> writes = [];

  @override
  Future<String> getUILanguage() async {
    final l = language;
    if (l == null) throw Exception('offline');
    return l;
  }

  @override
  Future<void> setUILanguage(String lang) async {
    writes.add(lang);
    language = lang;
  }
}

void main() {
  tearDown(() => L10n.setLocale(MemoLocale.en));

  Future<LocaleNotifier> notifier(_Api api, Map<String, Object> saved) async {
    SharedPreferences.setMockInitialValues(saved);
    return LocaleNotifier(await SharedPreferences.getInstance(), api);
  }

  test('a chosen language reaches a backend that has none', () async {
    final api = _Api('');
    await (await notifier(api, {'memo_locale': 'tr'})).shareChoiceWithBackend();
    expect(api.writes, ['tr']);
  });

  test('the default of a fresh install decides nothing', () async {
    final api = _Api('');
    await (await notifier(api, {})).shareChoiceWithBackend();
    expect(api.writes, isEmpty);
  });

  test('a language the backend already has stays', () async {
    final api = _Api('en');
    await (await notifier(api, {'memo_locale': 'tr'})).shareChoiceWithBackend();
    expect(api.writes, isEmpty);
  });

  test('an unreachable backend is not an error', () async {
    final api = _Api(null);
    await (await notifier(api, {'memo_locale': 'tr'})).shareChoiceWithBackend();
    expect(api.writes, isEmpty);
  });
}
