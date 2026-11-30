// pdf.js's viewer (pdf_viewer.mjs) takes pdf.js from globalThis.pdfjsLib
// when it loads; viewer.ts imports this module just before it.
import { pdfjs } from '../../lib/pdfjs'

;(globalThis as { pdfjsLib?: unknown }).pdfjsLib = pdfjs
