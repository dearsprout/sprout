/**
 * The desktop shared avatar: one avatar moves between its places on the screen. The centre and
 * the size each follow a spring (stiffness 325, damping 30, mass 0.4). A move across more of the window than
 * max(33 % of its width, 480) fades out (140 ms, 220 ms when leaving the assistant panel), jumps and fades back in.
 */
export type AvatarBox = { cx: number; cy: number; w: number; h: number };

export const avatarSpring = { stiffness: 325, damping: 30, mass: 0.4 } as const;
export const avatarFade = { out: 140, outFromPanel: 220, in: 140 } as const;

const keys = ["cx", "cy", "w", "h"] as const;

/** Advances every axis by `seconds`, in 4 ms steps. Returns true once all axes rest on the target. */
export function stepAvatarSpring(position: AvatarBox, velocity: AvatarBox, target: AvatarBox, seconds: number) {
  const { stiffness, damping, mass } = avatarSpring;
  let left = Math.min(seconds, 0.1);
  while (left > 0) {
    const dt = Math.min(left, 0.004);
    left -= dt;
    for (const key of keys) {
      const force = -stiffness * (position[key] - target[key]) - damping * velocity[key];
      velocity[key] += (force / mass) * dt;
      position[key] += velocity[key] * dt;
    }
  }
  const rest = keys.every((key) => Math.abs(position[key] - target[key]) < 0.01 && Math.abs(velocity[key]) < 0.01);
  if (rest) for (const key of keys) { position[key] = target[key]; velocity[key] = 0; }
  return rest;
}

/** Fades instead of flying when the centre moves further across than max(33 % of the window, 480). */
export function avatarMoveFades(fromCx: number, toCx: number, windowWidth: number) {
  return Math.abs(toCx - fromCx) > Math.max(windowWidth * 0.33, 480);
}

export function boxOf(rect: { left: number; top: number; width: number; height: number }): AvatarBox {
  return { cx: rect.left + rect.width / 2, cy: rect.top + rect.height / 2, w: rect.width, h: rect.height };
}
