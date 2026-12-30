import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/providers.dart';
import '../../../core/theme/app_theme.dart';

/// Screen 19: Security settings (Biometric authentication, MFA, active sessions).
class SecurityScreen extends ConsumerStatefulWidget {
  const SecurityScreen({super.key});

  @override
  ConsumerState<SecurityScreen> createState() => _SecurityScreenState();
}

class _SecurityScreenState extends ConsumerState<SecurityScreen> {
  bool _biometricEnabled = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    final enabled = await ref.read(tokenStoreProvider).isBiometricEnabled();
    if (mounted) setState(() => _biometricEnabled = enabled);
  }

  Future<void> _toggleBiometric(bool next) async {
    if (next) {
      final ok = await ref.read(biometricServiceProvider).authenticate(reason: 'Enable biometric authentication');
      if (!ok) return;
    }
    await ref.read(tokenStoreProvider).setBiometricEnabled(next);
    if (mounted) setState(() => _biometricEnabled = next);
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('Security')),
      body: ListView(
        padding: const EdgeInsets.all(20),
        children: [
          Card(
            child: SwitchListTile(
              title: const Text('Biometric Authentication', style: TextStyle(fontWeight: FontWeight.w600)),
              subtitle: const Text('Use fingerprint or Face ID to unlock Nusantara Finance'),
              value: _biometricEnabled,
              activeThumbColor: AppColors.gold,
              onChanged: _toggleBiometric,
            ),
          ),
          const SizedBox(height: 12),
          Card(
            child: ListTile(
              leading: const Icon(Icons.phonelink_lock, color: AppColors.navy),
              title: const Text('Multi-Factor Authentication (TOTP)'),
              subtitle: const Text('Protect logins and high-value transfers'),
              trailing: const Icon(Icons.chevron_right),
              onTap: () => context.push('/mfa'),
            ),
          ),
        ],
      ),
    );
  }
}
