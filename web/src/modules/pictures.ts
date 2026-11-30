// Pictures: images in Files. Not an app of its own (it lives in Files):
// the picture viewer for every image kind, SVG included (zoom, pinch,
// swipe, tiers of sharpness), the editor and the SVG code view behind
// it, a Picture section in a file's details (size, camera, date, place), and
// batch actions on a selection. The editor, the code view, the section
// and the batch dialog load only when used. Without the picture engine on
// the server (Boot.pictures) pictures still open in the viewer, drawn by
// the browser, and nothing else is offered.
import { currentBoot } from '../lib/boot'
import { lazyNamed, type HearthModule } from '../shell/modules'
import { isPicture } from '../screens/files/image/kinds'

const on = () => !!currentBoot()?.pictures

export const pictures: HearthModule = {
  id: 'pictures', name: 'Pictures', icon: 'image', order: 98, kind: 'part',
  fileActions: {
    // Before the plain viewer (100), which takes everything else.
    openWith: [{ id: 'picture', order: 95, accepts: (it) => isPicture(it) && !it.crypt, component: lazyNamed(() => import('../screens/files/image/PictureViewer'), 'PictureViewer') }],
    details: [{ id: 'picture', label: 'Picture', order: 60, accepts: (it) => on() && isPicture(it) && !it.crypt, component: lazyNamed(() => import('../screens/files/image/PictureTab'), 'PictureSection') }],
    selection: [{ id: 'pictures-batch', label: 'Edit pictures', icon: 'pictures', order: 10, accepts: (items) => on() && items.every((it) => isPicture(it) && !it.crypt), dialog: lazyNamed(() => import('../screens/files/image/Batch'), 'Batch') }],
  },
}
