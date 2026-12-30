import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/theme/app_theme.dart';
import 'auth_providers.dart';

/// Screen 5: MFA 6-digit TOTP verification screen.
class MfaScreen extends ConsumerStatefulWidget {
  const MfaScreen({super.key});

  @override
  ConsumerState<MfaScreen> createState() => _MfaScreenState();
}

class _MfaScreenState extends ConsumerState<MfaScreen> {
  final _codeCtrl = TextEditingController();

  @override
  void dispose() {
    _codeCtrl.dispose();
    super.dispose();
  }

  Future<void> _verify() async {
    final st = ref.read(authControllerProvider);
    final res = await ref.read(authControllerProvider.notifier).login(
          st.mfaPendingEmail ?? '',
          st.mfaPendingPassword ?? '',
          mfaCode: _codeCtrl.text,
        );
    if (res == 'ok' && mounted) {
      context.go('/home');
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(authControllerProvider);
    return Scaffold(
      appBar: AppBar(title: const Text('Multi-Factor Verification')),
      body: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            const Icon(Icons.lock_clock, size: 52, color: AppColors.navy),
            const SizedBox(height: 16),
            const Text('Enter 6-digit authenticator code', style: TextStyle(fontSize: 20, fontWeight: FontWeight.bold, color: AppColors.navy)),
            const SizedBox(height: 16),
            TextField(
              key: const Key('mfa_code_field'),
              controller: _codeCtrl,
              keyboardType: TextInputType.number,
              maxLength: 6,
              decoration: const InputDecoration(labelText: '6-digit TOTP code'),
            ),
            if (state.error != null) Text(state.error!, style: const TextStyle(color: AppColors.error)),
            const SizedBox(height: 16),
            ElevatedButton(
              key: const Key('mfa_verify_btn'),
              onPressed: state.isLoading ? null : _verify,
              child: const Text('Verify & Continue'),
            ),
          ],
        ),
      ),
    );
  }
}
