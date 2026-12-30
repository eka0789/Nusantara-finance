import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/providers.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import 'auth_providers.dart';

/// Screen 4: Login screen with biometric sign-in option.
class LoginScreen extends ConsumerStatefulWidget {
  const LoginScreen({super.key});

  @override
  ConsumerState<LoginScreen> createState() => _LoginScreenState();
}

class _LoginScreenState extends ConsumerState<LoginScreen> {
  final _emailCtrl = TextEditingController();
  final _passwordCtrl = TextEditingController();

  @override
  void dispose() {
    _emailCtrl.dispose();
    _passwordCtrl.dispose();
    super.dispose();
  }

  Future<void> _submit() async {
    final result = await ref.read(authControllerProvider.notifier).login(_emailCtrl.text, _passwordCtrl.text);
    if (!mounted) return;
    if (result == 'ok') {
      context.go('/home');
    } else if (result == 'mfa_required') {
      context.push('/mfa');
    }
  }

  Future<void> _biometricLogin() async {
    final ok = await ref.read(biometricServiceProvider).authenticate(reason: 'Sign in to Nusantara Finance');
    if (!ok || !mounted) return;
    final restored = await ref.read(authControllerProvider.notifier).bootstrapSession();
    if (restored && mounted) {
      context.go('/home');
    } else if (mounted) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('No active secure session found. Please sign in with password.')),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(authControllerProvider);
    return Scaffold(
      appBar: AppBar(title: const Text('Sign In')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: ListView(
              padding: const EdgeInsets.all(24),
              children: [
                const Text('Welcome back', style: TextStyle(fontSize: 24, fontWeight: FontWeight.bold, color: AppColors.navy)),
                const SizedBox(height: 24),
                TextField(
                  key: const Key('login_email_field'),
                  controller: _emailCtrl,
                  keyboardType: TextInputType.emailAddress,
                  decoration: const InputDecoration(labelText: 'Email Address'),
                ),
                const SizedBox(height: 16),
                TextField(
                  key: const Key('login_password_field'),
                  controller: _passwordCtrl,
                  obscureText: true,
                  decoration: const InputDecoration(labelText: 'Password'),
                ),
                if (state.error != null) ...[
                  const SizedBox(height: 12),
                  Text(state.error!, style: const TextStyle(color: AppColors.error)),
                ],
                const SizedBox(height: 24),
                ElevatedButton(
                  key: const Key('login_submit_btn'),
                  onPressed: state.isLoading ? null : _submit,
                  child: state.isLoading ? const CircularProgressIndicator(color: AppColors.white) : const Text('Sign In'),
                ),
                const SizedBox(height: 12),
                OutlinedButton.icon(
                  key: const Key('login_biometric_btn'),
                  onPressed: _biometricLogin,
                  icon: const Icon(Icons.fingerprint),
                  label: const Text('Sign In with Biometrics'),
                ),
                TextButton(
                  onPressed: () => context.go('/register'),
                  child: const Text('New to Nusantara Finance? Create Account'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
