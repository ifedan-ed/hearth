# Makes the separation fixture: ghostscript's output with its tint
# transforms replaced by Type 0 sampled functions into DeviceRGB, as a
# book printer's file (InDesign) writes them.
import sys, zlib, pikepdf
src, dst = sys.argv[1], sys.argv[2]
p = pikepdf.open(src)
def sampled(to):
    # 255 samples from paper white (tint 0) to the ink (tint 1).
    data = bytearray()
    for i in range(255):
        t = i / 254
        for c in to:
            data.append(round(255 * (1 - t + t * c)))
    s = pikepdf.Stream(p, bytes(data))
    s.FunctionType = 0
    s.Domain = [0, 1]
    s.Range = [0, 1, 0, 1, 0, 1]
    s.Size = [255]
    s.BitsPerSample = 8
    s.Encode = [0, 254]
    s.Decode = [0, 1, 0, 1, 0, 1]
    return s
cs = p.pages[0].Resources.ColorSpace
for name, arr in cs.items():
    ink = (0, 0, 0) if str(arr[1]) == '/Black' else (0.82, 0.1, 0.2)
    cs[name] = pikepdf.Array([pikepdf.Name.Separation, arr[1], pikepdf.Name.DeviceRGB, sampled(ink)])
p.docinfo['/Producer'] = 'Hearth test fixture (ghostscript, sampled tints)'
p.save(dst)
