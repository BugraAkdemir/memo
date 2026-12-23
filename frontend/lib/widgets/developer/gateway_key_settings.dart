import 'package:flutter/material.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/dev_gateway.dart';
import '../../screens/developer_screen.dart' show copyableValueBox, sectionLabel;

/// The gateway's API key. The switch only decides whether programs on Memo's
/// own computer need it: a request from any other device always does (the
/// backend's devGatewayRequireKey), so the key is shown with the switch off
/// too. Hiding it left people with a 401 and no key to be seen.
class GatewayKeySettings extends StatelessWidget {
  final DevGatewayConfig config;
  final ValueChanged<bool> onRequireChanged;

  /// Null while a change is being saved.
  final VoidCallback? onRegenerate;

  const GatewayKeySettings({
    super.key,
    required this.config,
    required this.onRequireChanged,
    required this.onRegenerate,
  });

  /// An account that is not an admin gets the key masked by the backend
  /// (maskSecret in internal/webserver/handlers_auth.go).
  bool get _masked => config.token.startsWith('••••');

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        // Material(transparency) gives this tile its own nearest Material
        // ancestor — the card's decorated Container above it would otherwise
        // hide the tile's background and ink splashes (framework assertion,
        // thrown on every build since this screen lives in AppShell's
        // IndexedStack and is built at startup).
        Material(
          type: MaterialType.transparency,
          child: SwitchListTile(
            title: Text(
              L10n.t('dev_gateway_require_key_label'),
              style: TextStyle(fontSize: 13, color: theme.textMain),
            ),
            subtitle: Text(
              L10n.t('dev_gateway_require_key_desc'),
              style: TextStyle(fontSize: 11, color: theme.textDim),
            ),
            value: config.requireAPIKey,
            onChanged: onRequireChanged,
            dense: true,
            contentPadding: EdgeInsets.zero,
            activeThumbColor: MemoTheme.accent,
            inactiveThumbColor: theme.textDim,
            inactiveTrackColor: theme.bgHover,
            trackOutlineColor: WidgetStateProperty.all(theme.borderHover),
          ),
        ),
        const SizedBox(height: 8),
        sectionLabel(context, L10n.t('dev_gateway_token_label')),
        const SizedBox(height: 6),
        if (_masked)
          Text(
            L10n.t('dev_gateway_token_admin_only'),
            style: TextStyle(fontSize: 12, color: theme.textDim),
          )
        else ...[
          copyableValueBox(context, config.token, monospace: true, borderColor: MemoTheme.accent),
          const SizedBox(height: 6),
          Align(
            alignment: Alignment.centerLeft,
            child: TextButton.icon(
              onPressed: onRegenerate,
              icon: const Icon(Icons.refresh, size: 16),
              label: Text(L10n.t('dev_gateway_rotate_token_button')),
            ),
          ),
        ],
      ],
    );
  }
}
