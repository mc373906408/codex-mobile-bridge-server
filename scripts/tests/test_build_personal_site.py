import importlib.util
from pathlib import Path
import tempfile
import unittest


script = Path(__file__).resolve().parents[1] / "build_personal_site.py"
spec = importlib.util.spec_from_file_location("build_personal_site", script)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class PersonalSiteBuildTests(unittest.TestCase):
    def test_preview_has_no_fictitious_filing_number(self):
        with tempfile.TemporaryDirectory() as directory:
            output = module.build_site(Path(directory) / "preview")
            document = (output / "index.html").read_text(encoding="utf-8")
            self.assertIn("自研工具开发日志", document)
            self.assertNotIn("beian.miit.gov.cn", document)
            self.assertNotIn("ICP备", document)
            self.assertTrue((output / "style.css").is_file())

    def test_production_requires_number_before_creating_output(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / "site"
            for number in ("", '蜀ICP备<script>号', "待审核", "川ICP备123号"):
                with self.subTest(number=number), self.assertRaises(ValueError):
                    module.build_site(output, production=True, icp_number=number)
                self.assertFalse(output.exists())

    def test_supplied_numbers_link_to_official_queries(self):
        # Synthetic format examples; these numbers are never used for deployment.
        with tempfile.TemporaryDirectory() as directory:
            badge = Path(directory) / "official.png"
            badge.write_bytes(b"test fixture")
            output = module.build_site(
                Path(directory) / "site",
                production=True,
                icp_number="川 ICP备 2026000000号-1",
                public_security_number="川公网安备51010000000000号",
                public_security_badge=badge,
            )
            document = (output / "index.html").read_text(encoding="utf-8")
            self.assertIn("川ICP备2026000000号-1", document)
            self.assertIn('href="https://beian.miit.gov.cn/"', document)
            self.assertIn("https://beian.mps.gov.cn/#/query/webSearch?code=51010000000000", document)
            self.assertIn('src="/public-security-badge.png"', document)

    def test_existing_directory_is_preserved(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / "site"
            output.mkdir()
            sentinel = output / "index.html"
            sentinel.write_text("existing content", encoding="utf-8")
            with self.assertRaises(FileExistsError):
                module.build_site(output)
            self.assertEqual(sentinel.read_text(encoding="utf-8"), "existing content")


if __name__ == "__main__":
    unittest.main()
