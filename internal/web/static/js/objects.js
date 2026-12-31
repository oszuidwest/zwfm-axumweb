"use strict";
/* Object numbers per kind of panel. Numbering starts at 1024. */
const Axum = {};

Axum.FBP = {                                   // panel with four faders
  display: (strip, line) => 1024 + line * 4 + strip,
  encoder: strip => 1032 + strip,
  encoderPush: strip => 1036 + strip,
  sw: (strip, k) => 1040 + k * 4 + strip,      // k 0-3 small, 4-7 large
  led: (strip, k) => 1072 + k * 4 + strip,
  fader: strip => 1104 + strip,
  touch: strip => 1108 + strip,
  onColor: (strip, k) => 1112 + (k - 4) * 4 + strip,   // k 4-7 only
  offColor: (strip, k) => 1128 + (k - 4) * 4 + strip,
};

Axum.CRM = {                                   // monitor panel
  sw: nr => 1023 + nr,                         // button 1-54
  encoder: 1078,
  encoderPush: 1079,
  ledBar: 1080,                                // 7 bits, 0x40 is the top one
  pot: nr => 1080 + nr,                        // knob 1-4
};

Axum.METER = {
  stereo: [
    { left: 1024, right: 1025, phase: 1026, labels: [1027, 1028] },
    { left: 1029, right: 1030, phase: 1031, labels: [1032, 1033] },
    { left: 1034, right: 1035, labels: [1036] },
    { left: 1037, right: 1038, labels: [1039] },
  ],
  /* dB and the place in percent of the height: fine at the top, coarse at the bottom, like a DIN meter. */
  scale: [[-50, 0], [-40, 7], [-30, 16], [-20, 31], [-10, 55], [-5, 70], [0, 85], [5, 100]],
  mainLabel: 1040,
  redlight: nr => 1040 + nr,                   // red light 1-8
  endEnabled: 1050, endHour: 1051, endMinute: 1052, endSecond: 1053,
  countDown: 1054,
  micTimer: 1094,
};

/* Fader position (0-1023) to dB, close to the console's default table: straight lines between these points.
   The table is for a panel with +10 dB at the top; with 0 dB at the top everything is 10 dB lower. */
Axum.CURVE = [[0, -138], [40, -60], [107, -50], [153, -40], [285, -30], [408, -20], [536, -10], [648, -5], [815, 0], [913, 5], [1021, 10]];
Axum.interpolate = (points, x) => {
  if (x <= points[0][0]) return points[0][1];
  for (let i = 1; i < points.length; i++) {
    const [x1, y1] = points[i], [x0, y0] = points[i - 1];
    if (x <= x1) return y0 + (y1 - y0) * (x - x0) / (x1 - x0);
  }
  return points[points.length - 1][1];
};
Axum.positionToDb = (pos, top = 0) => pos < 25 ? -Infinity : Axum.interpolate(Axum.CURVE, pos) - 10 + top;
Axum.dbToPosition = (db, top = 0) => Math.round(Axum.interpolate(Axum.CURVE.map(([p, d]) => [d, p]), db + 10 - top));
Axum.formatDb = db => db === -Infinity ? Axum.t("closed") : db.toLocaleString(Axum.language, { minimumFractionDigits: 1, maximumFractionDigits: 1, signDisplay: "exceptZero" }) + " dB";
