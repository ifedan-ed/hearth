// The type a voice message is recorded in: AAC in MP4 first, which every
// browser and both phone platforms play (Hearth Talk on iPhone cannot play
// WebM), then WebM where MP4 is not recorded (Firefox). Its own
// small file so the test needs none of the recorder's imports.
export const RECORD_TYPES = ['audio/mp4;codecs=mp4a.40.2', 'audio/mp4', 'audio/webm;codecs=opus', 'audio/webm']

// recordType is the first of RECORD_TYPES the browser records, or '' (the
// browser's own choice).
export function recordType(): string {
  if (typeof MediaRecorder === 'undefined') return ''
  return RECORD_TYPES.find((t) => MediaRecorder.isTypeSupported(t)) ?? ''
}
