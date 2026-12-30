import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/providers.dart';
import '../../../core/theme/app_theme.dart';

/// Screen 2: Onboarding screen with Navy/Gold premium Indonesian fintech intro.
class OnboardingScreen extends ConsumerWidget {
  const OnboardingScreen({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    return Scaffold(
      backgroundColor: AppColors.navy,
      body: SafeArea(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              const Spacer(),
              const Icon(Icons.shield_outlined, color: AppColors.gold, size: 72),
              const SizedBox(height: 24),
              const Text(
                'Trusted Financial Core\nfor Nusantara',
                style: TextStyle(color: AppColors.white, fontSize: 30, fontWeight: FontWeight.bold, height: 1.2),
              ),
              const SizedBox(height: 14),
              const Text(
                'Double-entry ledger accuracy, instant transfers, QR payments, and bank-grade security in one unified app.',
                style: TextStyle(color: AppColors.goldSoft, fontSize: 15, height: 1.5),
              ),
              const Spacer(),
              ElevatedButton(
                key: const Key('onboarding_get_started_btn'),
                style: ElevatedButton.styleFrom(backgroundColor: AppColors.gold, foregroundColor: AppColors.navy),
                onPressed: () async {
                  await ref.read(tokenStoreProvider).setOnboardingComplete();
                  if (context.mounted) context.go('/register');
                },
                child: const Text('Create Account'),
              ),
              const SizedBox(height: 12),
              OutlinedButton(
                key: const Key('onboarding_sign_in_btn'),
                style: OutlinedButton.styleFrom(
                  foregroundColor: AppColors.white,
                  side: const BorderSide(color: AppColors.gold),
                ),
                onPressed: () async {
                  await ref.read(tokenStoreProvider).setOnboardingComplete();
                  if (context.mounted) context.go('/login');
                },
                child: const Text('Sign In'),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
