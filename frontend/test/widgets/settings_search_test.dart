import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/system_install.dart';
import 'package:memo_flutter/widgets/settings/settings_search.dart';

SettingsHit? _search(int tab, String titleKey, String query) => searchSettingsTab(
      tab: tab,
      title: L10n.t(titleKey),
      titleKey: titleKey,
      query: query,
    );

void main() {
  tearDown(() => L10n.setLocale(MemoLocale.en));

  test('every page has words to be found by, in both languages', () {
    for (var tab = 0; tab <= 30; tab++) {
      expect(settingsTopics.where((t) => t.tab == tab), isNotEmpty,
          reason: 'tab $tab is missing in settingsTopics');
    }
    for (final topic in settingsTopics) {
      for (final key in [topic.keywords, ...topic.labels]) {
        expect(L10n.inAllLanguages(key), hasLength(2), reason: key);
      }
    }
  });

  test('the words people actually type find the page', () {
    const wanted = {
      'tema': (30, 'tab_appearance'),
      'theme': (30, 'tab_appearance'),
      'karanlık': (30, 'tab_appearance'),
      'hafıza': (3, 'memory'),
      'hafiza': (3, 'memory'),
      'memory': (3, 'memory'),
      'language': (0, 'general'),
      'dil': (0, 'general'),
      'ngrok': (15, 'remote_access'),
      'şifre': (20, 'tab_accounts'),
      'password': (20, 'tab_accounts'),
      'telemetri': (28, 'tab_privacy'),
      'güncelleme': (17, 'about'),
      'update': (17, 'about'),
      'yedek': (14, 'backup'),
    };
    for (final locale in MemoLocale.values) {
      L10n.setLocale(locale);
      wanted.forEach((query, page) {
        expect(_search(page.$1, page.$2, query), isNotNull,
            reason: '"$query" in $locale');
      });
      expect(_search(3, 'memory', 'ngrok'), isNull);
    }
  });

  test('a Memo of the system has no tray, mascot or uninstalling', () {
    addTearDown(() => debugPartOfSystem = null);
    expect(partOfSystem, isFalse);
    expect(generalSectionAvailable(GeneralSection.desktop), isTrue);
    debugPartOfSystem = true;
    expect(generalSectionAvailable(GeneralSection.desktop), isFalse);
    expect(generalSectionAvailable(GeneralSection.cli), isFalse);
    expect(generalSectionAvailable(GeneralSection.basics), isTrue);
  });

  test('a hit says why, unless the name of the page says it already', () {
    L10n.setLocale(MemoLocale.tr);
    expect(_search(3, 'memory', 'bellek')!.reason, isNotNull);
    expect(_search(3, 'memory', 'hafıza')!.reason, isNull);
    expect(_search(3, 'memory', '')!.reason, isNull);
  });

  test('a setting of the General page leads to its section', () {
    expect(_search(0, 'general', L10n.t('agent_mode_section'))!.section,
        GeneralSection.features);
    expect(_search(0, 'general', L10n.t('language'))!.section, GeneralSection.basics);
  });
}
