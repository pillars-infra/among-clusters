import importlib.util
import io
import tarfile
import unittest
from pathlib import Path

spec=importlib.util.spec_from_file_location('pin_release_image',Path(__file__).with_name('pin-release-image.py'))
module=importlib.util.module_from_spec(spec);spec.loader.exec_module(module)
IMAGE='ghcr.io/customer/among-clusters';DIGEST='sha256:'+'b'*64
VALUES='image:\n  repository: "ghcr.io/old/among-clusters"\n  digest: "sha256:'+'a'*64+'"\nidentity:\n  digest: retained\n'

def archive(name,values,children=()):
    output=io.BytesIO()
    with tarfile.open(fileobj=output,mode='w:gz') as tar:
        for path,data in [(name+'/values.yaml',values.encode()),*children]:
            item=tarfile.TarInfo(path);item.size=len(data);tar.addfile(item,io.BytesIO(data))
    return output.getvalue()

class ReleaseImageTests(unittest.TestCase):
    def test_pin_is_exact_and_unrelated_digest_retained(self):
        text=module.pin_values(VALUES,IMAGE,DIGEST)
        self.assertIn('repository: "'+IMAGE+'"',text)
        self.assertIn('digest: "'+DIGEST+'"',text)
        self.assertIn('identity:\n  digest: retained',text)
        with self.assertRaises(ValueError):module.pin_values('other: value\n',IMAGE,DIGEST)
    def test_reject_stale_subchart_even_inside_umbrella(self):
        stale=archive('among-clusters-agent',VALUES)
        with self.assertRaises(ValueError):module.verify_archive(stale,IMAGE,DIGEST)
        good=module.pin_values(VALUES,IMAGE,DIGEST)
        hub=archive('among-clusters-hub',good)
        bundle=archive('among-clusters','hub: {}\n', [('among-clusters/charts/among-clusters-hub-1.0.0.tgz',hub),('among-clusters/charts/among-clusters-agent-1.0.0.tgz',stale)])
        with self.assertRaises(ValueError):module.verify_archive(bundle,IMAGE,DIGEST)
        agent=archive('among-clusters-agent',good)
        bundle=archive('among-clusters','hub: {}\n',[('among-clusters/charts/among-clusters-hub-1.0.0.tgz',hub),('among-clusters/charts/among-clusters-agent-1.0.0.tgz',agent)])
        module.verify_archive(bundle,IMAGE,DIGEST)

    def test_verify_helm_expanded_dependency_layout(self):
        good=module.pin_values(VALUES,IMAGE,DIGEST)
        children=[('among-clusters/charts/'+child+'/values.yaml',good.encode()) for child in ('among-clusters-hub','among-clusters-agent')]
        module.verify_archive(archive('among-clusters','hub: {}\n',children),IMAGE,DIGEST)
        children[1]=(children[1][0],VALUES.encode())
        with self.assertRaises(ValueError):module.verify_archive(archive('among-clusters','hub: {}\n',children),IMAGE,DIGEST)
