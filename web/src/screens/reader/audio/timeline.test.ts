import { describe, expect, it } from 'vitest'
import { chapterAt, chapterEnd, clampTime, clock, long, percentOf, previousStart, trackAt, type Chapter, type Track } from './timeline'

const track = (start: number, duration: number): Track => ({ file: 1, name: 'x', mime: 'audio/mpeg', size: 1, start, duration })
const tracks = [track(0, 60), track(60, 30), track(90, 120)]
const chapters: Chapter[] = [{ title: 'One', start: 0, track: 0 }, { title: 'Two', start: 60, track: 1 }, { title: 'Three', start: 90, track: 2 }]

describe('an audiobook time line', () => {
  it('places a moment in its track', () => {
    expect(trackAt(tracks, 0)).toEqual({ index: 0, offset: 0 })
    expect(trackAt(tracks, 59.5)).toEqual({ index: 0, offset: 59.5 })
    expect(trackAt(tracks, 60)).toEqual({ index: 1, offset: 0 })
    expect(trackAt(tracks, 100)).toEqual({ index: 2, offset: 10 })
    // Past the end: the last track's end, never outside it.
    expect(trackAt(tracks, 999)).toEqual({ index: 2, offset: 120 })
    expect(trackAt([], 5)).toEqual({ index: 0, offset: 0 })
  })
  it('places a moment in its chapter', () => {
    expect(chapterAt(chapters, 0)).toBe(0)
    expect(chapterAt(chapters, 59.9)).toBe(0)
    expect(chapterAt(chapters, 60)).toBe(1)
    expect(chapterAt(chapters, 500)).toBe(2)
    expect(chapterEnd(chapters, 0, 210)).toBe(60)
    expect(chapterEnd(chapters, 2, 210)).toBe(210)
  })
  it('goes back to the chapter start, then to the one before', () => {
    expect(previousStart(chapters, 75)).toBe(60)
    expect(previousStart(chapters, 61)).toBe(0)
    expect(previousStart(chapters, 2)).toBe(0)
  })
  it('writes times', () => {
    expect(clock(0)).toBe('0:00')
    expect(clock(123.9)).toBe('2:03')
    expect(clock(3723)).toBe('1:02:03')
    expect(clock(123, true)).toBe('0:02:03')
    expect(long(20)).toBe('under a minute')
    expect(long(45 * 60)).toBe('45 min')
    expect(long(3 * 3600 + 12 * 60)).toBe('3 h 12 min')
    expect(long(7200)).toBe('2 h')
  })
  it('keeps moments inside the book', () => {
    expect(clampTime(-4, 100)).toBe(0)
    expect(clampTime(400, 100)).toBe(100)
    expect(clampTime(Number.NaN, 100)).toBe(0)
    expect(percentOf(50, 200)).toBe(25)
    expect(percentOf(5, 0)).toBe(0)
  })
})
