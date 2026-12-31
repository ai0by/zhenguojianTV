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
}
