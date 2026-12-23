import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/local_session_state.dart';
import 'package:memo_flutter/core/pairing_link.dart';

void main() {
  test('a link survives being shown and read again', () {
    const link = PairingLink('http://192.168.1.5:8090', 'memo-0a1b2c');
    expect(link.toString(), 'http://192.168.1.5:8090/#pair=memo-0a1b2c');
    final read = PairingLink.parse('  ${link.toString()} ');
    expect(read.address, link.address);
    expect(read.token, link.token);
  });

  test('without a token it is the plain address', () {
    expect(const PairingLink('http://192.168.1.5:8090').toString(),
        'http://192.168.1.5:8090');
    final typed = PairingLink.parse(' 192.168.1.5 ');
    expect(typed.address, '192.168.1.5');
    expect(typed.token, '');
  });

  test('nothing but a token is taken for a token', () {
    for (final junk in ['', 'a b', '<script>', 'x/y', 'a%20b']) {
      expect(PairingLink.parse('http://h:8090/#pair=$junk').token, '', reason: junk);
    }
    expect(PairingLink.parse('http://h:8090/#/').token, '');
  });

  test('only addresses a phone at home can open, the usual network first', () {
    expect(
      homeNetworkAddresses([
        'http://127.0.0.1:8090',
        'http://10.0.0.4:8090',
        'http://192.168.1.5:8090',
        'http://100.90.1.2:8090',
        'http://memo.example.ts.net:8090',
        'https://abc.ngrok.app',
        'http://172.20.0.3:8090',
      ]),
      ['http://192.168.1.5:8090', 'http://10.0.0.4:8090', 'http://172.20.0.3:8090'],
    );
  });

  test('pairing replaces whoever was signed in here', () async {
    SharedPreferences.setMockInitialValues({
      'memo_session_role': 'user',
      'memo_session_permissions': '{}',
      'memo_session_username': 'kid',
      'memo_server_install_id': 'an-older-install',
      'memo_locale': 'tr',
    });
    final prefs = await SharedPreferences.getInstance();
    await applyPairingToken(prefs, 'memo-0a1b2c');
    expect(prefs.getString('memo_remote_access_token'), 'memo-0a1b2c');
    expect(prefs.getBool('memo_auth_setup_done'), isTrue);
    expect(prefs.getString('memo_session_role'), isNull);
    expect(prefs.getString('memo_session_permissions'), isNull);
    expect(prefs.getString(serverInstallIdKey), isNull);
    expect(prefs.getString('memo_locale'), 'tr');
  });
}
