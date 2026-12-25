import {lazy, Suspense, useEffect, useState} from 'react';
import {ManagementBar} from '@/components/ManagementBar';
import {Notice, PageHeader} from '@/components/shared';
import {AddAccountDialog} from '@/components/AddAccountDialog';
import {currentPage, type PageId} from '@/lib/pages';


const views: Record<PageId, React.LazyExoticComponent<() => React.JSX.Element>> = {
  overview: lazy(() => import('./Overview')),
  accounts: lazy(() => import('./Accounts')),
  nodes: lazy(() => import('./Nodes')),
  usage: lazy(() => import('./Stats')),
  models: lazy(() => import('./Models')),
  keys: lazy(() => import('./Keys')),
  logs: lazy(() => import('./Logs')),
  audit: lazy(() => import('./Audit')),
  config: lazy(() => import('./Policy')),
};

export default function Console({logout}: {logout: () => Promise<void>}) {
  const [hash, setHash] = useState(location.hash);
  const [addOpen, setAddOpen] = useState(false);
  const page = currentPage(hash);
  const View = views[page.id];

  useEffect(() => {
    function navigate() {
      setHash(location.hash);
      setAddOpen(false);
      window.scrollTo(0, 0);
    }
    window.addEventListener('hashchange', navigate);
    return () => window.removeEventListener('hashchange', navigate);
  }, []);

  useEffect(() => {
    document.title = `${page.label} · WorkBuddy Mesh`;
    return () => {
      document.title = 'WorkBuddy Mesh · 控制台';
    };
  }, [page]);

  return (
    <div className="shell">
      <ManagementBar page={page} logout={logout} add={() => setAddOpen(true)} />
      <main className="view">
        {!['accounts', 'nodes', 'overview','usage'].includes(page.id) && <PageHeader id={page.id} />}
        <Suspense fallback={<Notice loading />}>
          <View key={hash} />
        </Suspense>
      </main>
      {addOpen && <AddAccountDialog close={() => setAddOpen(false)} />}
    </div>
  );
}
