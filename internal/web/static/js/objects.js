"use strict";
Axum.scale = [[-50, 0], [-40, 7], [-30, 16], [-20, 31], [-10, 55], [-5, 70], [0, 85], [5, 100]];
/* Fader position (0-1023) to dB: points from the console's default table, linear in between.
   The table is for a panel with +10 dB at the top; with 0 dB at the top everything is 10 dB lower. */
Axum.curve = [[25, -90], [41, -60], [107, -50], [153, -40], [285, -30], [408, -20], [536, -10], [648, -5], [815, 0], [913, 5], [1021, 10]];
Axum.interpolate = (points, x) => {
  let [x0, y0] = points[0];
  if (x <= x0) return y0;
  for (const [x1, y1] of points) {
    if (x <= x1) return y0 + (y1 - y0) * (x - x0) / (x1 - x0);
    x0 = x1;
    y0 = y1;
  }
  return y0;
};
Axum.positionToDb = (pos, top = 0) => pos < 25 ? -Infinity : Axum.interpolate(Axum.curve, pos) - 10 + top;
Axum.formatDb = db => db === -Infinity ? Axum.t("closed") : db.toLocaleString(Axum.language, { minimumFractionDigits: 1, maximumFractionDigits: 1, signDisplay: "exceptZero" }) + " dB";
