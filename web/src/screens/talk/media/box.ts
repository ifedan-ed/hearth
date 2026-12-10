// box is a picture's shown size in a message: scaled down to fit at most
// maxW wide and maxH tall, never up. One function for the picture, its
// stand-in while it is opened (Rich.tsx) and the stand-in while the media
// chunk loads (Talk.tsx), so all three take the same room.
export function box(w: number, h: number, maxW = 280, maxH = 240) {
  const k = Math.min(1, maxW / Math.max(1, w), maxH / Math.max(1, h))
  return { width: Math.round(w * k), height: Math.round(h * k) }
}
