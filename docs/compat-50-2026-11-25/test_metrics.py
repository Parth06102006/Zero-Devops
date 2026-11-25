import unittest
from metrics import gate, summarize
class Metrics(unittest.TestCase):
 def test_wrong_body_or_http_or_foreign_redirect_fails(self):
  self.assertTrue(gate(200,b'Hi app','Hi','app','http://app:8080/'))
  for code,body,url in [(302,b'Hi','http://app/'),(200,b'other','http://app/'),(200,b'Hi','http://other/')]: self.assertFalse(gate(code,body,'Hi','app',url))
 def test_missing_is_not_zero(self):
  self.assertEqual(summarize([None,None]),{'n':0});self.assertEqual(summarize([None,0,6])['median'],3)
