import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/providers.dart';
import '../../../core/theme/app_theme.dart';
import 'auth_providers.dart';

/// Screen 1: Splash screen — bootstraps secure session and routes appropriately.
class SplashScreen extends ConsumerStatefulWidget {
  const SplashScreen({super.key});

  @override
  ConsumerState<SplashScreen> createState() => _SplashScreenState();
}

class _SplashScreenState extends ConsumerState<SplashScreen> {
  @override
  void initState() {
    super.initState();
    _init();
  }

  Future<void> _init() async {
    final store = ref.read(tokenStoreProvider);
    final bioEnabled = await store.isBiometricEnabled();
    var authed = false;
    if (bioEnabled) {
      final bioOk = await ref.read(biometricServiceProvider).authenticate(
            reason: 'Authenticate to unlock your Nusantara Finance session',
          );
      if (bioOk) {
        authed = await ref.read(authControllerProvider.notifier).bootstrapSession();
      }
    } else {
      authed = await ref.read(authControllerProvider.notifier).bootstrapSession();
    }
    final onboarded = await store.isOnboardingComplete();
    if (!mounted) return;
    if (authed) {
      context.go('/home');
    } else if (onboarded) {
      context.go('/login');
    } else {
      context.go('/onboarding');
    }
  }

  @override
  Widget build(BuildContext context) {
    return const Scaffold(
      backgroundColor: AppColors.navy,
      body: Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.account_balance, color: AppColors.gold, size: 64),
            SizedBox(height: 16),
            Text(
              'Nusantara Finance',
              style: TextStyle(color: AppColors.white, fontSize: 26, fontWeight: FontWeight.bold, letterSpacing: 0.5),
            ),
            SizedBox(height: 8),
            Text(
              'Modern Indonesian Digital Banking',
              style: TextStyle(color: AppColors.goldSoft, fontSize: 14),
            ),
            SizedBox(height: 32),
            CircularProgressIndicator(color: AppColors.gold),
          ],
        ),
      ),
    );
  }
}
