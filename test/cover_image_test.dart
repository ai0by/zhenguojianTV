import 'dart:async';
import 'dart:io';

import 'package:duanju_app/core_bridge.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/widgets.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'fixtures.dart';

class CoverFixtureRepository extends FixtureRepository {
  final attempts = <bool>[];

  @override
  Future<String> cover(Drama drama, {bool force = false}) async {
    attempts.add(force);
    if (!force) {
      throw AppFailure('合成海报首次请求失败');
    }
    return File('test/fixtures/cover.png').absolute.path;
  }
}

class AutoRetryCoverRepository extends FixtureRepository {
  final attempts = <bool>[];
  final String failureCode;
  AutoRetryCoverRepository({this.failureCode = ''});

  @override
  Future<String> cover(Drama drama, {bool force = false}) async {
    attempts.add(force);
    if (attempts.length == 1) {
      throw AppFailure('合成海报失败', code: failureCode);
    }
    return File('test/fixtures/cover.png').absolute.path;
  }
}

/// 可控时序的假仓库：记录每次请求的 force/manual，请求结果由测试
/// 逐个完成，用来验证自动重试在途、手动接管与迟到结果的时序。
class ManualCoverRepository extends FixtureRepository {
  final attempts = <({bool force, bool manual})>[];
  final completers = <Completer<String>>[];

  @override
  Future<String> coverFor(
    Drama drama,
    Object owner, {
    bool force = false,
    bool manual = false,
  }) {
    attempts.add((force: force, manual: manual));
    final completer = Completer<String>();
    completers.add(completer);
    return completer.future;
  }
}

Widget coverWidget(AppRepository repository) => MaterialApp(
  home: Center(
    child: SizedBox(
      width: 100,
      height: 150,
      child: CachedCoverImage(
        drama: FixtureRepository.free,
        repository: repository,
        placeholder: const SizedBox(),
      ),
    ),
  ),
);

void main() {
  testWidgets('failed cover can retry and render a decoded local file', (
    tester,
  ) async {
    final repository = CoverFixtureRepository();
    // 用 Center 给 SizedBox 松约束：直接作为 MaterialApp.home 时路由会给
    // 满屏紧约束，SizedBox 的 100×150 会被忽略，解码宽度就不再是 100dp 了。
    final widget = MaterialApp(
      home: Center(
        child: SizedBox(
          width: 100,
          height: 150,
          child: CachedCoverImage(
            drama: FixtureRepository.free,
            repository: repository,
            placeholder: const SizedBox(),
          ),
        ),
      ),
    );
    await tester.pumpWidget(widget);
    await tester.pumpAndSettle();
    expect(find.byTooltip('重试海报'), findsOneWidget);
    Object? decodeFailure;
    // 0.9.3：封面改成按显示宽度 × 像素比解码（100dp × dpr，夹在 160..720），
    // 预热的 ResizeImage 宽度要和它一致才会命中同一份图片缓存。
    final decodeWidth = (100 * tester.view.devicePixelRatio).round().clamp(
      160,
      720,
    );
    await tester.runAsync(() async {
      await precacheImage(
        ResizeImage.resizeIfNeeded(
          decodeWidth,
          null,
          FileImage(File('test/fixtures/cover.png').absolute),
        ),
        tester.element(find.byType(CachedCoverImage)),
        onError: (error, stack) => decodeFailure = error,
      );
    });
    expect(decodeFailure, isNull);
    await tester.tap(find.byTooltip('重试海报'));
    await tester.pumpAndSettle();
    expect(repository.attempts, [false, true]);
    expect(find.byType(Image), findsOneWidget);
    final image = tester.widget<Image>(find.byType(Image));
    final provider = image.image as ResizeImage;
    expect(provider.width, decodeWidth);
    expect(provider.imageProvider, isA<FileImage>());
    expect(tester.widget<RawImage>(find.byType(RawImage)).image, isNotNull);
    await tester.pumpWidget(widget);
    await tester.pumpAndSettle();
    expect(repository.attempts, [false, true]);
    expect(tester.takeException(), isNull);
  });

  testWidgets('auto retry forces past negative cache, queue timeout retries',
      (tester) async {
    final repository = AutoRetryCoverRepository();
    await tester.pumpWidget(coverWidget(repository));
    await tester.pump();
    // 首次自动重试延迟为 1500ms + 随机 0~1199ms，必须盖过上限才会触发。
    await tester.pump(const Duration(milliseconds: 3000));
    await tester.pump();
    // 失败写入 45s 负缓存，自动重试必须 force，否则被负缓存吞掉。
    expect(repository.attempts, [false, true]);

    final queued = AutoRetryCoverRepository(
      failureCode: 'cover_queue_timeout',
    );
    await tester.pumpWidget(coverWidget(queued));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 3000));
    await tester.pump();
    expect(queued.attempts, [false, false]);
    expect(tester.takeException(), isNull);
  });

  testWidgets(
    'failed state stays during auto retry, manual tap takes over',
    (tester) async {
      final repository = ManualCoverRepository();
      await tester.pumpWidget(coverWidget(repository));
      await tester.pump();
      expect(repository.attempts, [(force: false, manual: false)]);
      expect(find.byTooltip('重试海报'), findsNothing);

      // 首次失败：失败态出现，等待自动重试定时器期间按钮常驻、无转圈。
      repository.completers[0].completeError(AppFailure('首次失败'));
      await tester.pump();
      await tester.pump();
      expect(find.byTooltip('重试海报'), findsOneWidget);
      expect(find.byType(CircularProgressIndicator), findsNothing);

      // 自动重试触发（1.5s + 随机 0~1199ms）在途：不切回 placeholder，
      // 按钮常驻可点并带小转圈，长按看原因可用。
      await tester.pump(const Duration(milliseconds: 3000));
      await tester.pump();
      expect(repository.attempts, [
        (force: false, manual: false),
        (force: true, manual: false),
      ]);
      expect(find.byTooltip('重试海报'), findsOneWidget);
      expect(find.byType(CircularProgressIndicator), findsOneWidget);
      await tester.longPress(find.byTooltip('重试海报'));
      await tester.pump();
      expect(find.text('封面加载失败原因'), findsOneWidget);
      await tester.tap(find.text('关闭'));
      await tester.pump();
      expect(find.byTooltip('重试海报'), findsOneWidget);

      // 手动点击接管：单独发 manual 请求，不并入自动在途请求。
      await tester.tap(find.byTooltip('重试海报'));
      await tester.pump();
      expect(repository.attempts, [
        (force: false, manual: false),
        (force: true, manual: false),
        (force: true, manual: true),
      ]);
      expect(find.byTooltip('重试海报'), findsOneWidget);
      expect(find.byType(CircularProgressIndicator), findsOneWidget);

      // 手动失败停在失败态；自动请求迟到的成功不覆盖手动状态。
      repository.completers[2].completeError(AppFailure('手动失败'));
      await tester.pump();
      await tester.pump();
      expect(find.byTooltip('重试海报'), findsOneWidget);
      expect(find.byType(CircularProgressIndicator), findsNothing);
      repository.completers[1].complete(
        File('test/fixtures/cover.png').absolute.path,
      );
      await tester.pump();
      await tester.pump();
      expect(find.byType(Image), findsNothing);
      expect(find.byTooltip('重试海报'), findsOneWidget);

      // 手动失败后 10s 内不再有新的自动尝试（覆盖 1.5/3/6s 三档）。
      await tester.pump(const Duration(seconds: 10));
      await tester.pump();
      expect(repository.attempts, hasLength(3));
      expect(find.byTooltip('重试海报'), findsOneWidget);
      expect(tester.takeException(), isNull);
    },
  );
}
