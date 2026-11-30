// Tasks: lists, subtasks and the smart views.
import { lazyScreen, type HearthModule } from '../shell/modules'
import { inFiles, inOverview, inToday } from '../home/views'

export const tasks: HearthModule = {
  id: 'tasks', name: 'Tasks', icon: 'checkSquare', route: '/tasks', order: 40, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/tasks/Tasks')),
  sections: [{ id: 'tasks', title: 'Tasks', icon: 'checkSquare', views: { files: inFiles('side', 20, 'Tasks'), overview: inOverview(60, 'Tasks'), today: inToday('mid', 10, 'ToDo') } }],
}
